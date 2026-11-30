package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/injection"
	"github.com/tlmcguire/aisai/internal/model"
)

const (
	findingsExecutableEnv = "AISAI_MCP_FINDINGS_EXECUTABLE"
	adapterTool           = "list_findings"
	maxAdapterMessage     = 1 << 20
	maxAdapterFindings    = 1000
	adapterTimeout        = 30 * time.Second
)

var adapterToken = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,79}$`)
var cwePattern = regexp.MustCompile(`^CWE-[1-9][0-9]{0,6}$`)

// FindingsImporter runs one explicitly configured local MCP adapter. It sends
// only the fixed, read-only list_findings request. The adapter runs as a
// trusted local program under the user's normal OS permissions.
type FindingsImporter struct {
	name string
	busy chan struct{}
	list func(context.Context, string) ([]scannerFinding, int, error)
}

// ScannerImport records an import without storing the external response.
type ScannerImport struct {
	Tool        string `json:"tool"`
	Imported    int    `json:"imported"`
	Duplicates  int    `json:"duplicates"`
	Invalid     int    `json:"invalid"`
	ResultBytes int    `json:"resultBytes"`
}

// FindingsImporterFromEnvironment returns nil unless the user opted in by
// setting AISAI_MCP_FINDINGS_EXECUTABLE to an absolute path.
func FindingsImporterFromEnvironment() (*FindingsImporter, error) {
	executable := strings.TrimSpace(os.Getenv(findingsExecutableEnv))
	if executable == "" {
		return nil, nil
	}
	return newFindingsImporter(executable)
}

func newFindingsImporter(executable string) (*FindingsImporter, error) {
	if !filepath.IsAbs(executable) {
		return nil, fmt.Errorf("%s requires an absolute executable path", findingsExecutableEnv)
	}
	executable, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return nil, fmt.Errorf("resolve configured findings adapter: %w", err)
	}
	info, err := os.Stat(executable)
	if err != nil {
		return nil, fmt.Errorf("inspect configured findings adapter: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the configured findings adapter must be a regular executable file")
	}
	name := strings.ToLower(filepath.Base(executable))
	if !adapterToken.MatchString(name) {
		name = "local-scanner"
	}
	return &FindingsImporter{
		name: name,
		busy: make(chan struct{}, 1),
		list: func(ctx context.Context, root string) ([]scannerFinding, int, error) {
			return listScannerFindings(ctx, executable, root)
		},
	}, nil
}

type scannerFinding struct {
	Path      string `json:"path"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	CWE       string `json:"cwe"`
	Rule      string `json:"rule"`
	Severity  string `json:"severity"`
	Message   string `json:"message"`
}

// Import merges normalized external observations into the selected audit.
func (i *FindingsImporter) Import(ctx context.Context, store *findings.Store, auditID, root string, packageForFile func(string) model.PURL) (ScannerImport, error) {
	if !filepath.IsAbs(root) || auditID == "" || store == nil {
		return ScannerImport{}, errors.New("an audit workspace and findings store are required")
	}
	result := ScannerImport{Tool: "mcp:" + i.name}
	select {
	case i.busy <- struct{}{}:
		defer func() { <-i.busy }()
	default:
		return result, errors.New("another scanner import is in progress")
	}

	workspace, err := os.OpenRoot(root)
	if err != nil {
		return result, fmt.Errorf("open the audit workspace: %w", err)
	}
	defer workspace.Close()
	ctx, cancel := context.WithTimeout(ctx, adapterTimeout)
	defer cancel()

	items, size, err := i.list(ctx, root)
	result.ResultBytes = size
	if err != nil {
		return result, err
	}
	existing, err := store.List(ctx, auditID, findings.Filter{})
	if err != nil {
		return result, err
	}
	type occurrence struct {
		file, cwe string
		line      int
	}
	seen := make(map[occurrence]struct{}, len(existing)+len(items))
	for _, f := range existing {
		seen[occurrence{f.File, strings.ToUpper(f.CWE), f.StartLine}] = struct{}{}
	}
	additions := make([]model.Finding, 0, len(items))
	for _, item := range items {
		f, ok := normalizeScannerFinding(workspace, result.Tool, item)
		if !ok {
			result.Invalid++
			continue
		}
		key := occurrence{f.File, f.CWE, f.StartLine}
		if _, duplicate := seen[key]; duplicate {
			result.Duplicates++
			continue
		}
		seen[key] = struct{}{}
		if packageForFile != nil {
			f.Package = packageForFile(f.File)
		}
		additions = append(additions, f)
	}
	result.Imported, err = store.Upsert(ctx, auditID, additions)
	return result, err
}

func normalizeScannerFinding(root *os.Root, source string, item scannerFinding) (model.Finding, bool) {
	clean := model.RelPath(item.Path)
	local := filepath.FromSlash(clean)
	if clean == "" || clean != item.Path || strings.ContainsAny(clean, "\\:") ||
		strings.IndexFunc(clean, unicode.IsControl) >= 0 || !filepath.IsLocal(local) {
		return model.Finding{}, false
	}
	for _, part := range strings.Split(clean, "/") {
		if strings.HasPrefix(part, ".") {
			return model.Finding{}, false
		}
	}
	info, err := root.Stat(local)
	if err != nil || !info.Mode().IsRegular() {
		return model.Finding{}, false
	}
	if item.EndLine == 0 {
		item.EndLine = item.StartLine
	}
	cwe := strings.ToUpper(strings.TrimSpace(item.CWE))
	severity := model.Severity(strings.ToLower(strings.TrimSpace(item.Severity)))
	message := strings.Join(strings.Fields(item.Message), " ")
	_, quarantined := injection.Detect(message)
	if item.StartLine < 1 || item.EndLine < item.StartLine || item.EndLine > 10_000_000 ||
		!cwePattern.MatchString(cwe) || !severity.Valid() || !adapterToken.MatchString(item.Rule) ||
		message == "" || len(message) > 1024 || quarantined ||
		strings.IndexFunc(message, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return model.Finding{}, false
	}
	rule := source + "/" + item.Rule
	return model.Finding{
		ID: model.FindingID(clean, item.StartLine, cwe, rule), Rule: rule, Tool: source,
		File: clean, StartLine: item.StartLine, EndLine: item.EndLine, CWE: cwe,
		Message: message, Severity: severity, Confidence: 0.5, State: model.StateOpen,
		Evidence: model.Evidence{Note: "Unverified observation from the configured local MCP findings adapter."},
	}, true
}

func listScannerFindings(ctx context.Context, executable, root string) ([]scannerFinding, int, error) {
	cmd := exec.CommandContext(ctx, executable)
	cmd.Dir = root
	cmd.Env = []string{}
	// Windows processes may need the system directory. No application
	// settings, API keys, or caller-supplied environment variables are passed.
	if value, ok := os.LookupEnv("SystemRoot"); ok {
		cmd.Env = append(cmd.Env, "SystemRoot="+value)
	}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, 0, errors.New("open the findings adapter input pipe")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, 0, errors.New("open the findings adapter output pipe")
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, 0, errors.New("start the configured findings adapter")
	}
	defer func() {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	list, size, err := readScannerFindings(stdin, stdout)
	if ctx.Err() != nil {
		return nil, size, ctx.Err()
	}
	return list, size, err
}

func readScannerFindings(stdin io.Writer, stdout io.Reader) ([]scannerFinding, int, error) {
	encoder := json.NewEncoder(stdin)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 16*1024), maxAdapterMessage)

	send := func(id int, method string, params any) error {
		msg := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
		if id != 0 {
			msg["id"] = id
		}
		if err := encoder.Encode(msg); err != nil {
			return errors.New("write MCP request to the findings adapter")
		}
		return nil
	}

	if err := send(1, "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": ServerName, "version": ServerVersion},
	}); err != nil {
		return nil, 0, err
	}
	initialization, _, err := readScannerResponse(scanner, 1)
	if err != nil {
		return nil, 0, err
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools json.RawMessage `json:"tools"`
		} `json:"capabilities"`
	}
	if json.Unmarshal(initialization, &init) != nil || len(init.Capabilities.Tools) == 0 ||
		!supportedScannerProtocol(init.ProtocolVersion) {
		return nil, 0, errors.New("findings adapter did not negotiate a supported MCP tools protocol")
	}
	if err := send(0, "notifications/initialized", map[string]any{}); err != nil {
		return nil, 0, err
	}
	if err := send(2, "tools/call", map[string]any{"name": adapterTool, "arguments": map[string]any{}}); err != nil {
		return nil, 0, err
	}
	raw, size, err := readScannerResponse(scanner, 2)
	if err != nil {
		return nil, size, err
	}
	var toolResult struct {
		IsError           bool            `json:"isError"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		Content           []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &toolResult) != nil || toolResult.IsError {
		return nil, size, errors.New("findings adapter reported an invalid tool result")
	}
	body := toolResult.StructuredContent
	if len(body) == 0 && len(toolResult.Content) == 1 && toolResult.Content[0].Type == "text" {
		body = json.RawMessage(toolResult.Content[0].Text)
	}
	var data struct {
		Findings []scannerFinding `json:"findings"`
	}
	if json.Unmarshal(body, &data) != nil || data.Findings == nil {
		return nil, size, errors.New("findings adapter must return a JSON findings array")
	}
	if len(data.Findings) > maxAdapterFindings {
		return nil, size, errors.New("findings adapter returned too many observations")
	}
	return data.Findings, size, nil
}

func supportedScannerProtocol(version string) bool {
	switch version {
	case ProtocolVersion, "2025-03-26", "2025-06-18", "2025-11-25":
		return true
	}
	return false
}

func readScannerResponse(scanner *bufio.Scanner, expected int) (json.RawMessage, int, error) {
	for range 8 {
		if !scanner.Scan() {
			return nil, 0, errors.New("findings adapter closed the stream or exceeded the message limit")
		}
		data := scanner.Bytes()
		var response struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      *int            `json:"id"`
			Method  string          `json:"method"`
			Result  json.RawMessage `json:"result"`
			Error   json.RawMessage `json:"error"`
		}
		if !utf8.Valid(data) || json.Unmarshal(data, &response) != nil || response.JSONRPC != "2.0" {
			return nil, len(data), errors.New("findings adapter sent invalid MCP traffic")
		}
		if response.ID == nil && strings.HasPrefix(response.Method, "notifications/") {
			continue
		}
		if response.ID == nil || *response.ID != expected || response.Method != "" || len(response.Error) != 0 || len(response.Result) == 0 {
			return nil, len(data), errors.New("findings adapter sent an unexpected MCP response")
		}
		return response.Result, len(data), nil
	}
	return nil, 0, errors.New("findings adapter sent too many notifications")
}
