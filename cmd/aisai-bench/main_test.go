package main

import (
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/bench"
)

func TestSanitizeTag(t *testing.T) {
	cases := map[string]string{
		"gemma3n:e4b":  "gemma3ne4b",
		"qwen3:8b":     "qwen38b",
		"model/name":   "modelname",
		"":             "",
		"llama-3.2-3b": "llama323b",
	}
	for in, want := range cases {
		if got := sanitizeTag(in); got != want {
			t.Errorf("sanitizeTag(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDefaultOutputPath(t *testing.T) {
	path := defaultOutputPath("gemma3n:e4b", time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC))
	want := filepath.Join("bench", "results", "benchmarkgemma3ne4b20261128.csv")
	if path != want {
		t.Errorf("default path = %q, want %q", path, want)
	}
}

func TestOutputTag(t *testing.T) {
	for _, tc := range []struct{ engine, baseline, model, override, want string }{
		{"llm", "", "gemma3n:e4b", "", "gemma3n:e4b"},
		{"bandit", "", "gemma3n:e4b", "", "Bandit"},
		{"llm", "always_safe", "gemma3n:e4b", "", "baselinealways_safe"},
		{"llm", "", "gemma3n:e4b", "custom", "custom"},
	} {
		if got := outputTag(tc.engine, tc.baseline, tc.model, tc.override); got != tc.want {
			t.Errorf("outputTag(%q, %q, %q, %q) = %q, want %q", tc.engine, tc.baseline, tc.model, tc.override, got, tc.want)
		}
	}
}

func TestRunTrainingDirectoryProducesSingleSampleCSV(t *testing.T) {
	dir := t.TempDir()
	for path, code := range map[string]string{
		"vulnerable/example.py":  "print('sample one')\n",
		"patched/example.py":     "print('sample two')\n",
		"patched/example.py.bak": "ignore this backup",
	} {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "results.csv")
	if err := run([]string{"--input", dir, "--out", out, "--baseline", "always_safe", "--no-metrics"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatalf("CSV has %d rows, error %v", len(rows), err)
	}
	cells := map[string]int{}
	for i, col := range rows[0] {
		cells[col] = i
	}
	for _, col := range []string{"sample_path", "benchmark_input_mode", "llm_expected_label"} {
		if _, exists := cells[col]; !exists {
			t.Fatalf("missing column %q", col)
		}
	}
	for i, expected := range []struct{ path, label string }{
		{"vulnerable/example.py", "vulnerable"}, {"patched/example.py", "safe"},
	} {
		row := rows[i+1]
		if row[cells["sample_path"]] != expected.path || row[cells["llm_expected_label"]] != expected.label ||
			row[cells["benchmark_input_mode"]] != "single" {
			t.Errorf("unexpected result for sample %s", expected.path)
		}
	}
}

func TestRunPublishesRealDatedCutoffMetrics(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.csv")
	if err := os.WriteFile(input, []byte("sample_label,code_sample,published_at\nsafe,print(1),2024-01-02\nsafe,print(2),2025-01-02\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	metricsPath := filepath.Join(dir, "metrics.json")
	if err := run([]string{
		"--input", input, "--out", filepath.Join(dir, "out.csv"), "--engine", "llm", "--dry-run",
		"--date-col", "published_at", "--model-cutoff", "2024-10-01", "--metrics-out", metricsPath, "--no-metrics",
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(metricsPath)
	if err != nil {
		t.Fatal(err)
	}
	var metrics bench.MetricsDocument
	if err := json.Unmarshal(raw, &metrics); err != nil {
		t.Fatal(err)
	}
	if len(metrics.Cutoff) != 1 {
		t.Fatalf("expected one cutoff report, got %d", len(metrics.Cutoff))
	}
	got := metrics.Cutoff[0]
	if got.Metadata.IsProxy || got.Metadata.ModelCutoff.Format(time.DateOnly) != "2024-10-01" ||
		got.Metadata.PostCutoffRows != 1 || got.Metadata.PreCutoffRows != 1 || len(got.Groups) != 3 ||
		got.Groups[1].Group != bench.GroupPostCutoff || got.Groups[1].Completed != 1 {
		t.Fatalf("unexpected cutoff metrics: %+v", got)
	}
}

// TestRunDryRun writes a benchmark CSV through the command and checks the
// schema of the result.
func TestRunDryRun(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.csv")
	input := "cve_id,vulnerable_code,fixed_code\n" +
		"CVE-1,\"import subprocess\nsubprocess.run(cmd, shell=True)\",\"import subprocess\nsubprocess.run(['ls'])\"\n"
	if err := os.WriteFile(in, []byte(input), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	out := filepath.Join(dir, "out.csv")

	if err := run([]string{
		"--input", in,
		"--out", out,
		"--engine", "both",
		"--dry-run",
		"--model", "stub-model",
	}); err != nil {
		t.Fatalf("run: %v", err)
	}

	f, err := os.Open(out)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer f.Close()
	records, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("got %d records, want a header and one row", len(records))
	}
	header := records[0]
	index := map[string]int{}
	for i, c := range header {
		index[c] = i
	}
	for _, col := range []string{
		"cve_id", "vulnerable_code", "fixed_code",
		"benchmark_input_mode", "expected_before", "expected_after",
		"llm_classification_before", "llm_classification_after",
		"llm_completed_before", "llm_completed_after",
		"llm_time_before", "llm_time_after", "llm_model",
		"bandit_classification_before", "bandit_classification_after",
		"bandit_completed_before", "bandit_completed_after",
		"bandit_time_before", "bandit_time_after", "bandit_model",
	} {
		if _, ok := index[col]; !ok {
			t.Errorf("the output is missing the column %q", col)
		}
	}
	row := records[1]
	if got := row[index["benchmark_input_mode"]]; got != "paired" {
		t.Errorf("benchmark_input_mode = %q", got)
	}
	if got := row[index["expected_before"]]; got != "vulnerable" {
		t.Errorf("expected_before = %q", got)
	}
	if got := row[index["expected_after"]]; got != "safe" {
		t.Errorf("expected_after = %q", got)
	}
	if got := row[index["bandit_classification_before"]]; got != "vulnerable" {
		t.Errorf("bandit_classification_before = %q", got)
	}
	if got := row[index["llm_classification_before"]]; got != "vulnerable" {
		t.Errorf("llm_classification_before = %q", got)
	}
}

// TestRunBaseline checks that a baseline run writes the llm_ prefix.
func TestRunBaseline(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.csv")
	input := "cve_id,vulnerable_code,fixed_code\n" +
		"CVE-1,\"import subprocess\nsubprocess.run(cmd, shell=True)\",\"import subprocess\nsubprocess.run(['ls'])\"\n"
	if err := os.WriteFile(in, []byte(input), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	out := filepath.Join(dir, "out.csv")

	if err := run([]string{
		"--input", in,
		"--out", out,
		"--baseline", "always_safe",
	}); err != nil {
		t.Fatalf("run: %v", err)
	}

	f, err := os.Open(out)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer f.Close()
	records, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	header := records[0]
	index := map[string]int{}
	for i, c := range header {
		index[c] = i
	}
	if _, ok := index["llm_classification_before"]; !ok {
		t.Errorf("the baseline output is missing the llm_ columns: %v", header)
	}
	if got := records[1][index["llm_model"]]; got != "baseline:always_safe" {
		t.Errorf("llm_model = %q, want baseline:always_safe", got)
	}
	if got := records[1][index["llm_classification_before"]]; got != "safe" {
		t.Errorf("llm_classification_before = %q, want safe", got)
	}
}
