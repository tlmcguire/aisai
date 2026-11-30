package model

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestRendererGraphContract(t *testing.T) {
	data, err := os.ReadFile("../../electron/src/api/types.ts")
	if err != nil {
		t.Fatal(err)
	}
	property := regexp.MustCompile(`(?m)^  (\w+)(\??): ([^;]+);`)
	for _, item := range []any{Graph{}, GraphNode{}, GraphEdge{}, SourceImport{}, Evidence{}} {
		typ := reflect.TypeOf(item)
		t.Run(typ.Name(), func(t *testing.T) {
			decl := regexp.MustCompile(`(?ms)^export interface ` + typ.Name() + ` \{\n(.*?)^\}`)
			match := decl.FindSubmatch(data)
			if len(match) == 0 {
				t.Fatalf("no renderer interface %s", typ.Name())
			}
			got := map[string]string{}
			for _, field := range property.FindAllSubmatch(match[1], -1) {
				got[string(field[1])+string(field[2])] = string(field[3])
			}
			want := map[string]string{}
			for field := range typ.Fields() {
				name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
				if options == "omitempty" {
					name += "?"
				}
				want[name] = rendererType(field.Type)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("renderer fields = %v\nGo JSON fields = %v", got, want)
			}
		})
	}
}

func rendererType(typ reflect.Type) string {
	if typ.Kind() == reflect.Pointer {
		return rendererType(typ.Elem())
	}
	if typ.Kind() == reflect.Slice {
		return rendererType(typ.Elem()) + "[]"
	}
	switch typ.Name() {
	case "int", "float64":
		return "number"
	case "bool":
		return "boolean"
	default:
		return typ.Name()
	}
}
