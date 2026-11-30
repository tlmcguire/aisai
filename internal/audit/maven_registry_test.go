package audit

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/deps"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
	"github.com/tlmcguire/aisai/internal/sast"
)

func TestMavenAuditAcquiresSourceAndJoinsAdvisories(t *testing.T) {
	var archive bytes.Buffer
	zipWriter := zip.NewWriter(&archive)
	file, err := zipWriter.Create("org/example/Example.java")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(file, "package org.example; public class Example {}\n"); err != nil {
		t.Fatal(err)
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	archiveBytes := archive.Bytes()
	checksum := fmt.Sprintf("%x", sha256.Sum256(archiveBytes))
	const root = "org.example:library"
	const dependency = "org.example:library-core"
	const transitive = "org.example-library:core"
	const version = "1.0.0"
	const advisoryID = "AISAI-TEST-MAVEN-FIXTURE"

	const rootPath = "/maven2/org/example/library/"
	const dependencyPath = "/maven2/org/example/library-core/"
	const transitivePath = "/maven2/org/example-library/core/"
	transport := registryFixtureTransport(func(req *http.Request) (*http.Response, error) {
		var body io.Reader
		switch req.URL.Host + req.URL.Path {
		case "repo.maven.apache.org" + rootPath + "maven-metadata.xml":
			body = strings.NewReader(`<metadata><versioning><release>1.0.0</release><versions><version>1.0.0</version></versions></versioning></metadata>`)
		case "repo.maven.apache.org" + rootPath + "1.0.0/library-1.0.0-sources.jar",
			"repo.maven.apache.org" + dependencyPath + "1.0.0/library-core-1.0.0-sources.jar",
			"repo.maven.apache.org" + transitivePath + "1.0.0/core-1.0.0-sources.jar":
			body = bytes.NewReader(archiveBytes)
		case "repo.maven.apache.org" + rootPath + "1.0.0/library-1.0.0-sources.jar.sha256",
			"repo.maven.apache.org" + dependencyPath + "1.0.0/library-core-1.0.0-sources.jar.sha256",
			"repo.maven.apache.org" + transitivePath + "1.0.0/core-1.0.0-sources.jar.sha256":
			body = strings.NewReader(checksum + "\n")
		case "api.deps.dev/v3/systems/MAVEN/packages/" + root + "/versions/" + version + ":dependencies":
			body = strings.NewReader(`{
				"nodes": [
					{"versionKey":{"system":"MAVEN","name":"org.example:library","version":"1.0.0"},"relation":"SELF"},
					{"versionKey":{"system":"MAVEN","name":"org.example:library-core","version":"1.0.0"},"relation":"DIRECT"},
					{"versionKey":{"system":"MAVEN","name":"org.example-library:core","version":"1.0.0"},"relation":"INDIRECT"}
				],
				"edges": [{"fromNode":0,"toNode":1},{"fromNode":1,"toNode":2}]
			}`)
		case "api.deps.dev/v3/systems/MAVEN/packages/" + root + "/versions/" + version:
			body = strings.NewReader(`{"licenses":["Apache-2.0"]}`)
		case "api.osv.dev/v1/querybatch":
			var batch struct {
				Queries []struct {
					Package struct{ Ecosystem, Name string }
					Version string
				}
			}
			if err := json.NewDecoder(req.Body).Decode(&batch); err != nil {
				return nil, err
			}
			results := make([]string, 0, len(batch.Queries))
			for _, q := range batch.Queries {
				if q.Package.Ecosystem != "Maven" || q.Version != version {
					return nil, fmt.Errorf("unexpected OSV query: %+v", q)
				}
				if q.Package.Name == dependency {
					results = append(results, `{"vulns":[{"id":"`+advisoryID+`"}]}`)
				} else {
					results = append(results, `{}`)
				}
			}
			body = strings.NewReader(`{"results":[` + strings.Join(results, ",") + `]}`)
		case "api.osv.dev/v1/vulns/" + advisoryID:
			body = strings.NewReader(fmt.Sprintf(`{"id":%q,"summary":"Synthetic test advisory","affected":[{"package":{"ecosystem":"Maven","name":%q},"versions":[%q]}]}`, advisoryID, dependency, version))
		default:
			t.Errorf("unexpected request: %s", req.URL)
			return nil, fmt.Errorf("unexpected fixture request: %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
	})
	reg, err := registry.NewMaven(registry.MavenOptions{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	store, err := findings.Open(filepath.Join(workspace, "findings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	done := make(chan model.Event, 1)
	manager := NewManager(Deps{
		Config:     &config.Config{Workspace: workspace},
		Registries: registry.NewSet(reg),
		Resolver:   deps.NewResolver(deps.Options{Transport: transport}),
		Store:      store,
		SAST:       sast.NewEngine(),
		Advisory:   advisory.New(advisory.Options{Transport: transport}),
		Emit: func(event model.Event) {
			if event.Type == model.EventAdvisories || event.Phase == "advisories" && event.Error != "" {
				done <- event
			}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := manager.CreateFor(ctx, registry.Maven, root, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Run(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	state, err := manager.audit(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	state.mu.RLock()
	var parsedFiles []string
	for _, file := range state.files {
		parsedFiles = append(parsedFiles, string(file.Path))
	}
	state.mu.RUnlock()
	if len(parsedFiles) != 3 || parsedFiles[1] == parsedFiles[2] {
		t.Fatalf("expected a distinct Java source per package, got %v", parsedFiles)
	}
	if _, err := manager.Scan(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-done:
		if event.Error != "" {
			t.Fatal(event.Error)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	graph, err := manager.Graph(ctx, a.ID)
	if err != nil || len(graph.Nodes) != 3 || len(graph.Edges) != 2 {
		t.Fatalf("graph = %+v, error = %v", graph, err)
	}
	want := model.PackageURLFor(registry.Maven, dependency, version)
	list, err := manager.Advisories(a.ID)
	if err != nil || len(list) != 1 || list[0].ID != advisoryID || list[0].Package != want {
		t.Fatalf("advisories = %+v, error = %v", list, err)
	}
}
