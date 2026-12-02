package ast

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"
)

// PythonSyntaxMinimum reports a lower bound established by recognized Python
// syntax. It returns an empty string for other languages, invalid source, or
// files with no recognized version-specific syntax.
func PythonSyntaxMinimum(path string, source []byte) string {
	lang := LanguageForPath(path)
	if lang == nil || lang.ID != LanguagePython || !utf8.Valid(source) {
		return ""
	}
	parser := acquireParser(lang)
	if parser == nil {
		return ""
	}
	defer releaseParser(lang, parser)
	tree := parser.ParseCtx(context.Background(), source, nil)
	if tree == nil {
		return ""
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return ""
	}
	cursor := root.Walk()
	defer cursor.Close()
	minor := 0
	for {
		node := cursor.Node()
		switch node.Kind() {
		case "string_start":
			start := string(source[node.StartByte():node.EndByte()])
			if quote := strings.IndexAny(start, "\"'"); quote > 0 && strings.ContainsAny(start[:quote], "fF") {
				minor = max(minor, 6)
			}
		case "named_expression", "positional_separator":
			minor = max(minor, 8)
		case "match_statement":
			minor = max(minor, 10)
		case "except_clause":
			if star := node.Child(1); star != nil && star.Kind() == "*" {
				minor = max(minor, 11)
			}
		case "type_alias_statement":
			return "3.12"
		case "class_definition", "function_definition":
			if node.ChildByFieldName("type_parameters") != nil {
				return "3.12"
			}
		}
		if cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				if minor == 0 {
					return ""
				}
				return "3." + strconv.Itoa(minor)
			}
		}
	}
}
