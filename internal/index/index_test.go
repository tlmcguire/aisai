package index

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/ast"
	"github.com/tlmcguire/aisai/internal/llm"
	"github.com/tlmcguire/aisai/internal/model"
)

// fakeProvider is an llm.Provider that returns fixed embeddings.
type fakeProvider struct {
	mu      sync.Mutex
	calls   int
	batches [][]string
	err     error
	vectors map[string][]float32
}

func (f *fakeProvider) ID() string   { return "fake" }
func (f *fakeProvider) Kind() string { return "fake" }

func (f *fakeProvider) Chat(ctx context.Context, req llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	ch := make(chan llm.StreamChunk, 1)
	ch <- llm.StreamChunk{Delta: ""}
	close(ch)
	return ch, nil
}

func (f *fakeProvider) Complete(ctx context.Context, req llm.CompletionRequest) (*llm.Completion, error) {
	return &llm.Completion{Text: "{}"}, nil
}

func (f *fakeProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	f.mu.Lock()
	f.calls++
	f.batches = append(f.batches, append([]string(nil), texts...))
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := make([][]float32, 0, len(texts))
	for _, t := range texts {
		if v, ok := f.vectors[t]; ok {
			out = append(out, v)
			continue
		}
		out = append(out, []float32{0, 1})
	}
	return out, nil
}

func (f *fakeProvider) Models(ctx context.Context) ([]string, error) { return nil, nil }

func (f *fakeProvider) Health(ctx context.Context) error { return nil }

func (f *fakeProvider) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// openTestIndex opens an index in a temporary directory.
func openTestIndex(t *testing.T) *Index {
	t.Helper()
	ix, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { ix.Close() })
	return ix
}

// testChunks returns two chunks with distinct vocabulary.
func testChunks() []model.Chunk {
	return []model.Chunk{
		{
			ID:         "c1",
			File:       "pkg/auth.py",
			StartLine:  10,
			EndLine:    20,
			Type:       model.ChunkFunc,
			SymbolPath: "pkg.auth.login",
			Content:    "def login(user):\n    return check_password_hash(user, 'alpha beta')",
		},
		{
			ID:         "c2",
			File:       "pkg/routes.py",
			StartLine:  1,
			EndLine:    5,
			Type:       model.ChunkFunc,
			SymbolPath: "pkg.routes.index",
			Content:    "def index():\n    return 'gamma'",
		},
	}
}

func TestFTS5IsAvailable(t *testing.T) {
	ix := openTestIndex(t)
	var name string
	err := ix.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='chunk_fts'`).Scan(&name)
	if err != nil {
		t.Fatalf("FTS5 table missing: %v", err)
	}
	if name != "chunk_fts" {
		t.Fatalf("table = %q", name)
	}
}

func TestAddChunksAndKeywordSearch(t *testing.T) {
	ix := openTestIndex(t)
	if err := ix.AddChunks("audit-1", testChunks()); err != nil {
		t.Fatalf("AddChunks: %v", err)
	}

	hits, keywordOnly, err := ix.Search("audit-1", "password hash", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !keywordOnly {
		t.Fatal("expected keyword-only search before embedding")
	}
	if len(hits) == 0 {
		t.Fatal("expected a hit")
	}
	if hits[0].Chunk.ID != "c1" {
		t.Fatalf("top hit = %s, want c1", hits[0].Chunk.ID)
	}
	if hits[0].Chunk.SymbolPath != "pkg.auth.login" {
		t.Fatalf("symbol = %q", hits[0].Chunk.SymbolPath)
	}
}

func TestCommonChunkIDsStayScopedToTheirAudit(t *testing.T) {
	ix := openTestIndex(t)
	first := testChunks()[0]
	second := first
	second.Content = "def second():\n    return 'zephyr'"
	for audit, chunk := range map[string]model.Chunk{"first": first, "second": second} {
		if err := ix.AddChunks(audit, []model.Chunk{chunk}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(audit, query, content string) {
		t.Helper()
		hits, _, err := ix.Search(audit, query, 5)
		if err != nil || len(hits) != 1 || hits[0].Chunk.AuditID != audit ||
			hits[0].Chunk.ID != first.ID || hits[0].Chunk.Content != content {
			t.Fatalf("search %s for %q: %+v, %v", audit, query, hits, err)
		}
	}
	check("first", "password", first.Content)
	check("second", "zephyr", second.Content)
	second.Content = "def second():\n    return 'leopard'"
	if err := ix.ReplaceFileChunks("second", second.File, []model.Chunk{second}); err != nil {
		t.Fatal(err)
	}
	check("first", "password", first.Content)
	check("second", "leopard", second.Content)
}

func TestOpenPreservesLegacyChunkIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	ix, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`ALTER TABLE chunks DROP COLUMN source_id`,
		`INSERT INTO chunks (chunk_id, audit_id, file, content) VALUES ('legacy-id','legacy','pkg.py','legacyfixture')`,
		`INSERT INTO chunk_fts (chunk_id, content) VALUES ('legacy-id','legacyfixture')`,
	} {
		if _, err := ix.db.Exec(stmt); err != nil {
			ix.Close()
			t.Fatal(err)
		}
	}
	if err := ix.Close(); err != nil {
		t.Fatal(err)
	}
	ix, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	hits, _, err := ix.Search("legacy", "legacyfixture", 1)
	if err != nil || len(hits) != 1 || hits[0].Chunk.ID != "legacy-id" {
		t.Fatalf("legacy hit = %+v, %v", hits, err)
	}
}

func TestIndex300FilesWithFixtureEmbeddings(t *testing.T) {
	provider := &fakeProvider{}
	checkIndex300Files(t, provider, "fixture-model")
	if provider.callCount() == 0 {
		t.Fatal("fixture provider did not receive an embedding request")
	}
}

func TestIndex300FilesWithLiveOllama(t *testing.T) {
	modelName := os.Getenv("AISAI_VERIFY_EMBED_MODEL")
	if modelName == "" {
		t.Skip("set AISAI_VERIFY_EMBED_MODEL to an installed local Ollama embedding model")
	}
	endpoint := os.Getenv("AISAI_VERIFY_OLLAMA_URL")
	if endpoint == "" {
		endpoint = "http://127.0.0.1:11434"
	}
	provider, err := llm.NewLoopbackOllama(llm.Options{URL: endpoint, EmbedModel: modelName})
	if err != nil {
		t.Fatal(err)
	}
	checkIndex300Files(t, provider, modelName)
}

func checkIndex300Files(t *testing.T, provider llm.Provider, modelName string) {
	t.Helper()
	ix := openTestIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	start := time.Now()
	const files = 300
	var chunks []model.Chunk
	for i := range files {
		file, err := ast.ParseString(fmt.Sprintf("pkg/module_%03d.py", i),
			fmt.Sprintf("def sample_%03d(value):\n    return value + %d\n", i, i))
		if err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, file.Chunks...)
	}
	if err := ix.AddChunks("audit-300", chunks); err != nil {
		t.Fatal(err)
	}
	var embedded int
	if err := ix.Embed(ctx, "audit-300", provider, modelName, func(done, _ int) { embedded = done }); err != nil {
		t.Fatal(err)
	}
	if embedded != files {
		t.Fatalf("embedded %d files, want %d files", embedded, files)
	}
	hits, _, err := ix.SearchInPath(ctx, "audit-300", "sample_299", "pkg/module_299.py", 5)
	if err != nil || len(hits) == 0 || hits[0].Chunk.File != "pkg/module_299.py" {
		t.Fatalf("last file was not searchable: %+v, %v", hits, err)
	}
	elapsed := time.Since(start)
	if elapsed >= time.Minute {
		t.Fatalf("indexing %d files took %s", files, elapsed)
	}
	t.Logf("parsed and indexed %d files with %s in %s", files, modelName, elapsed)
}

func TestEmbedBatchesAndCachesVectors(t *testing.T) {
	ix := openTestIndex(t)
	if err := ix.AddChunks("audit-1", testChunks()); err != nil {
		t.Fatalf("AddChunks: %v", err)
	}
	provider := &fakeProvider{vectors: map[string][]float32{
		"def login(user):\n    return check_password_hash(user, 'alpha beta')": {1, 0},
		"def index():\n    return 'gamma'":                                     {0, 1},
	}}

	var lastDone, lastTotal int
	err := ix.Embed(context.Background(), "audit-1", provider, "embed-model", func(done, total int) {
		lastDone, lastTotal = done, total
	})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if provider.callCount() != 1 {
		t.Fatalf("provider calls = %d, want 1 batched call", provider.callCount())
	}
	if lastDone != 2 || lastTotal != 2 {
		t.Fatalf("progress = (%d,%d), want (2,2)", lastDone, lastTotal)
	}

	// Re-indexing unchanged content must not call the provider again.
	if err := ix.AddChunks("audit-1", testChunks()); err != nil {
		t.Fatalf("AddChunks: %v", err)
	}
	if err := ix.Embed(context.Background(), "audit-1", provider, "embed-model", nil); err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if provider.callCount() != 1 {
		t.Fatalf("provider calls = %d, want the cached vectors to be reused", provider.callCount())
	}

	st, err := ix.Status("audit-1")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Ready || st.Chunks != 2 || st.Embedded != 2 {
		t.Fatalf("status = %+v", st)
	}
	if st.KeywordOnly {
		t.Fatal("expected embedded status")
	}
	if st.Phase != PhaseComplete {
		t.Fatalf("phase = %q", st.Phase)
	}
}

func TestShortChunksRemainSearchableWithoutEmbedding(t *testing.T) {
	ix := openTestIndex(t)
	const auditID = "audit-short"
	chunk := model.Chunk{ID: "small", File: "small.py", StartLine: 1, EndLine: 1, Content: "token = 1"}
	if err := ix.AddChunks(auditID, []model.Chunk{chunk}); err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{}
	if err := ix.Embed(context.Background(), auditID, provider, "embed-model", nil); err != nil {
		t.Fatal(err)
	}
	hits, keywordOnly, err := ix.Search(auditID, "token", 1)
	if err != nil || !keywordOnly || len(hits) != 1 || hits[0].Chunk.ID != chunk.ID {
		t.Fatalf("short chunk search: hits=%v, keywordOnly=%t, err=%v", hits, keywordOnly, err)
	}
	st, err := ix.Status(auditID)
	if err != nil || st.Phase != PhaseComplete || st.Progress != 1 || st.Embedded != 0 || provider.callCount() != 0 {
		t.Fatalf("short-only index: status=%+v, provider calls=%d, err=%v", st, provider.callCount(), err)
	}
}

func TestSearchFusesKeywordAndVectorRankings(t *testing.T) {
	ix := openTestIndex(t)
	if err := ix.AddChunks("audit-1", testChunks()); err != nil {
		t.Fatalf("AddChunks: %v", err)
	}
	provider := &fakeProvider{vectors: map[string][]float32{
		"def login(user):\n    return check_password_hash(user, 'alpha beta')": {1, 0},
		"def index():\n    return 'gamma'":                                     {0, 1},
		"synonym":                                                              {1, 0},
	}}
	if err := ix.Embed(context.Background(), "audit-1", provider, "embed-model", nil); err != nil {
		t.Fatalf("Embed: %v", err)
	}

	// "synonym" appears in no chunk: only the vector ranking can find it.
	hits, keywordOnly, err := ix.Search("audit-1", "synonym", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if keywordOnly {
		t.Fatal("expected a hybrid search")
	}
	if len(hits) == 0 {
		t.Fatal("expected a hit from the vector ranking")
	}
	if hits[0].Chunk.ID != "c1" {
		t.Fatalf("top hit = %s, want c1", hits[0].Chunk.ID)
	}
	if hits[0].Score <= 0 {
		t.Fatalf("score = %v", hits[0].Score)
	}
	if hits[0].KeywordScore != 0 || hits[0].VectorScore != hits[0].Score {
		t.Fatalf("vector-only score contributions = %+v", hits[0])
	}
	hits, _, err = ix.Search("audit-1", "gamma", 5)
	if err != nil || len(hits) == 0 {
		t.Fatalf("hybrid search: hits=%v, err=%v", hits, err)
	}
	top := hits[0]
	if top.Chunk.ID != "c2" || top.KeywordScore <= 0 || top.VectorScore <= 0 ||
		top.Score != top.KeywordScore+top.VectorScore {
		t.Fatalf("hybrid score contributions = %+v", top)
	}
}

func TestEmbedFailureIsReportedAndLeavesKeywordSearchUsable(t *testing.T) {
	ix := openTestIndex(t)
	if err := ix.AddChunks("audit-1", testChunks()); err != nil {
		t.Fatalf("AddChunks: %v", err)
	}
	provider := &fakeProvider{err: errors.New("provider down")}

	err := ix.Embed(context.Background(), "audit-1", provider, "embed-model", nil)
	if err == nil {
		t.Fatal("expected the embedding failure to be returned")
	}

	st, err := ix.Status("audit-1")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.KeywordOnly {
		t.Fatal("expected keyword-only status after the failure")
	}
	if st.Embedded != 0 {
		t.Fatalf("embedded = %d", st.Embedded)
	}

	hits, keywordOnly, err := ix.Search("audit-1", "password", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !keywordOnly || len(hits) == 0 {
		t.Fatalf("keyword search broke: keywordOnly=%v hits=%d", keywordOnly, len(hits))
	}
}

func TestSecretFilesAreNotIndexed(t *testing.T) {
	ix := openTestIndex(t)
	chunks := []model.Chunk{
		{ID: "s1", File: "pkg/.env", Content: "SECRET=1"},
		{ID: "s2", File: "pkg/key.pem", Content: "-----BEGIN-----"},
		{ID: "s3", File: "pkg/app.py", Content: "print('hello')"},
	}
	if err := ix.AddChunks("audit-1", chunks); err != nil {
		t.Fatalf("AddChunks: %v", err)
	}
	st, err := ix.Status("audit-1")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Chunks != 1 {
		t.Fatalf("chunks = %d, want 1", st.Chunks)
	}
}

func TestCosineAndVectorRoundTrip(t *testing.T) {
	vec := []float32{1, 2, 3}
	got, err := decodeVector(encodeVector(vec))
	if err != nil {
		t.Fatalf("decodeVector: %v", err)
	}
	if len(got) != 3 || got[2] != 3 {
		t.Fatalf("round trip = %v", got)
	}
	if c := cosine([]float32{1, 0}, []float32{1, 0}); c < 0.999 {
		t.Fatalf("cosine = %v", c)
	}
	if c := cosine([]float32{1, 0}, []float32{0, 1}); c != 0 {
		t.Fatalf("cosine = %v", c)
	}
	if c := cosine([]float32{0, 0}, []float32{1, 0}); c != 0 {
		t.Fatalf("cosine = %v", c)
	}
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Fatal("expected an error")
	}
}

var _ llm.Provider = (*fakeProvider)(nil)
