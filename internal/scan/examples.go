package scan

import (
	"github.com/tlmcguire/aisai/internal/ast"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/sast"
)

// trainingExamples contains minimal remediation excerpts from bench/train.
// The desktop detector uses this fixed selection without opening corpus files
// at runtime or copying surrounding source into a system message.
var trainingExamples = []Example{
	// vulnerable/340_1.py and patched/340_1.py, in TLS client setup.
	{CWE: "CWE-295", Vulnerable: "context = ssl._create_unverified_context()", Patched: "context = ssl.create_default_context()"},
	// vulnerable/1002_1.py and patched/1002_1.py, in app startup.
	{CWE: "CWE-489", Vulnerable: "app.run(debug=True)", Patched: "app.run()"},
	// vulnerable/772_1.py and patched/772_1.py, in a cryptographic hash helper.
	{CWE: "CWE-327", Vulnerable: "return hashlib.md5(data.encode()).hexdigest()", Patched: "return hashlib.sha256(data.encode()).hexdigest()"},
	// vulnerable/766_1.py and patched/766_1.py, in temporary file creation.
	{CWE: "CWE-377", Vulnerable: "temp_file_name = tempfile.mktemp(prefix='Makefile-conf-')", Patched: "with tempfile.NamedTemporaryFile(delete=False) as temp_file:\n    temp_file_name = temp_file.name"},
}

var exampleClassifier = sast.NewEngine()

func selectTrainingExamples(chunk model.Chunk) []Example {
	if !isPythonID(chunk.Language) {
		return nil
	}
	file, _ := ast.ParseString("audit-snippet.py", chunk.Content)
	classes := make(map[string]bool)
	for _, finding := range exampleClassifier.Scan([]*ast.File{file}) {
		classes[finding.CWE] = true
	}
	// Matching weakness classes rank first. Corpus order breaks ties and
	// supplies two examples even when the static scanner has no match.
	selected := make([]Example, 0, 3)
	for _, example := range trainingExamples {
		if classes[example.CWE] {
			selected = append(selected, example)
			if len(selected) == cap(selected) {
				return selected
			}
		}
	}
	for _, example := range trainingExamples {
		if len(selected) >= 2 {
			break
		}
		if !classes[example.CWE] {
			selected = append(selected, example)
		}
	}
	return selected
}
