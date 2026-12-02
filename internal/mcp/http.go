package mcp

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const streamableProtocolVersion = "2025-06-18"

// HTTPHandler serves JSON responses over MCP Streamable HTTP. It uses a
// local bearer token and refuses browser origins. There is no unsolicited
// event stream, so clients can use the JSON response to each POST.
func (s *Server) HTTPHandler(token string) (http.Handler, error) {
	if len(token) < 32 || strings.ContainsAny(token, " \r\n\t") {
		return nil, errors.New("set AISAI_MCP_TOKEN to a token of at least 32 non-whitespace characters")
	}
	expected := []byte("Bearer " + token)
	// Limit long-running model and scan requests to one RPC at a time.
	// Audit-specific tools receive an explicit ID at the HTTP boundary.
	var requests sync.Mutex
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Origin") != "" || !localMCPHost(r.Host) {
			http.Error(w, "forbidden host or origin", http.StatusForbidden)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), expected) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "use POST to send an MCP message", http.StatusMethodNotAllowed)
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			http.Error(w, "MCP requires application/json", http.StatusUnsupportedMediaType)
			return
		}
		if protocol := r.Header.Get("MCP-Protocol-Version"); protocol != "" && protocol != streamableProtocolVersion {
			http.Error(w, "unsupported MCP protocol version", http.StatusBadRequest)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		dec := json.NewDecoder(r.Body)
		var req jsonrpcRequest
		if err := dec.Decode(&req); err != nil {
			writeMCPResponse(w, http.StatusBadRequest, jsonrpcResponse{
				JSONRPC: "2.0", ID: json.RawMessage("null"),
				Error: &jsonrpcError{Code: codeParseError, Message: "invalid JSON-RPC message"},
			})
			return
		}
		if req.JSONRPC != "2.0" || dec.Decode(new(any)) != io.EOF {
			writeMCPResponse(w, http.StatusBadRequest, jsonrpcResponse{
				JSONRPC: "2.0", ID: json.RawMessage("null"),
				Error: &jsonrpcError{Code: codeInvalidRequest, Message: "expected one JSON-RPC 2.0 message"},
			})
			return
		}
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}

		var result any
		var rpcErr *jsonrpcError
		requests.Lock()
		func() {
			defer requests.Unlock()
			if r.Context().Err() != nil {
				rpcErr = &jsonrpcError{Code: codeInternalError, Message: "request canceled"}
			} else if req.Method == "tools/call" && !s.httpAuditExplicit(req.Params) {
				rpcErr = &jsonrpcError{Code: codeInvalidParams, Message: "this tool requires an explicit audit_id over HTTP"}
			} else {
				result, rpcErr = s.dispatch(r.Context(), &req)
			}
		}()
		if req.Method == "initialize" && rpcErr == nil {
			result.(map[string]any)["protocolVersion"] = streamableProtocolVersion
		}
		writeMCPResponse(w, http.StatusOK, jsonrpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rpcErr})
	}), nil
}

func localMCPHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func (s *Server) httpAuditExplicit(raw json.RawMessage) bool {
	var call struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if json.Unmarshal(raw, &call) != nil {
		return true // The normal dispatcher returns the argument error.
	}
	s.mu.RLock()
	tool := s.tools[call.Name]
	s.mu.RUnlock()
	props, _ := tool.InputSchema["properties"].(map[string]any)
	_, takesID := props["audit_id"]
	return !takesID || strings.TrimSpace(ArgString(call.Arguments, "audit_id")) != ""
}

func writeMCPResponse(w http.ResponseWriter, status int, response jsonrpcResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(response)
}

// ListenLoopback serves MCP on a numeric loopback address.
func (s *Server) ListenLoopback(address, token string) (*http.Server, net.Listener, error) {
	host, _, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	if err != nil || ip == nil || !ip.IsLoopback() {
		return nil, nil, errors.New("MCP HTTP requires a numeric loopback host and port")
	}
	handler, err := s.HTTPHandler(token)
	if err != nil {
		return nil, nil, err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, nil, err
	}
	return &http.Server{
		Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 30 * time.Second,
	}, listener, nil
}
