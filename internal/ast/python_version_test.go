package ast

import "testing"

func TestPythonSyntaxMinimum(t *testing.T) {
	tests := []struct{ name, path, source, want string }{
		{"no bound", "main.py", "name = 'example'\n", ""},
		{"plain f-string", "main.py", `value = Fr"example"`, "3.6"},
		{"assignment expression", "main.py", "if (size := len(items)):\n    pass\n", "3.8"},
		{"positional-only parameter", "main.py", "def consume(item, /):\n    pass\n", "3.8"},
		{"match and earlier feature", "main.py", "match value:\n    case 0: pass\nname = f'{value}'\n", "3.10"},
		{"exception group", "main.py", "try:\n    pass\nexcept * ValueError:\n    pass\n", "3.11"},
		{"plain exception", "main.py", "try:\n    pass\nexcept ValueError:\n    pass\n", ""},
		{"type alias", "main.pyi", "type Text = str\n", "3.12"},
		{"generic definition", "main.pyi", "def identity[T](value: T) -> T: ...\n", "3.12"},
		{"older type syntax", "main.pyi", "value: list[str]\n", ""},
		{"plain string with feature text", "main.py", `value = 'type Text = str; except* ValueError'`, ""},
		{"parse error", "main.py", "type Text = str\nbroken = (\n", ""},
		{"other language", "main.txt", "type Text = str\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PythonSyntaxMinimum(tt.path, []byte(tt.source)); got != tt.want {
				t.Errorf("minimum = %q, want %q", got, tt.want)
			}
		})
	}
}
