package oas2jsonschema

// LIVES HERE, RUNS THERE. Copy into
//   <oasgen-provider>/go/oasgen-provider/internal/tools/oas2jsonschema/
// and run:
//   GLANCE_RENDER=<helm template output of this chart> \
//     go test ./internal/tools/oas2jsonschema/ -run TestGlanceImageSpec -v
// See README.md. Measured at oasgen-provider 1.0.0.
//
// THE QUESTION. What does adding the update verb change in what oasgen GENERATES for Image?
//   spec.tags    must be a uniqueItems array (the controller compares such an array as a set, and the CRD
//                refuses a duplicate Glance would collapse, which the observed set could then never equal);
//   spec.required, every other spec property, and the whole status schema must be exactly what they were
//                before: the update body is not allowed to widen or narrow the CRD.
// "What they were before" is written down below, not recomputed, so the test cannot drift with the chart.
//
// THE CONTROL. The same document with uniqueItems removed from the CREATE body (the one the spec is built
// from) must lose it in the spec: otherwise the assertion reads something other than the document.

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"

	sigsyaml "sigs.k8s.io/yaml"
)

func gisGenerate(t *testing.T, mutate func(oas string) string) (spec, status map[string]interface{}, warnings []string) {
	t.Helper()
	p := os.Getenv("GLANCE_RENDER")
	if p == "" {
		t.Fatal("VOID: GLANCE_RENDER is unset; point it at the output of `helm template` for chart/")
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("VOID: %v", err)
	}
	var docs []map[string]interface{}
	for _, part := range strings.Split(string(raw), "\n---\n") {
		var d map[string]interface{}
		if err := sigsyaml.Unmarshal([]byte(part), &d); err != nil || len(d) == 0 {
			continue
		}
		docs = append(docs, d)
	}
	str := func(m map[string]interface{}, k string) string { s, _ := m[k].(string); return s }
	for _, d := range docs {
		if str(d, "kind") != "RestDefinition" {
			continue
		}
		sp, _ := d["spec"].(map[string]interface{})
		res, _ := sp["resource"].(map[string]interface{})
		if str(res, "kind") != "Image" {
			continue
		}
		parts := strings.Split(strings.TrimPrefix(str(sp, "oasPath"), "configmap://"), "/")
		var oas string
		for _, c := range docs {
			md, _ := c["metadata"].(map[string]interface{})
			if str(c, "kind") == "ConfigMap" && str(md, "name") == parts[1] {
				data, _ := c["data"].(map[string]interface{})
				oas = str(data, parts[2])
			}
		}
		if oas == "" {
			t.Fatal("VOID: no OAS for Image")
		}
		oas = mutate(oas)
		var verbs []Verb
		for _, r := range res["verbsDescription"].([]interface{}) {
			vm := r.(map[string]interface{})
			v := Verb{Action: str(vm, "action"), Method: str(vm, "method"), Path: str(vm, "path")}
			for _, key := range []string{"requestFieldMapping", "fieldMapping"} {
				rfm, _ := vm[key].([]interface{})
				for _, e := range rfm {
					em := e.(map[string]interface{})
					v.FieldMapping = append(v.FieldMapping, FieldMappingEntry{InPath: str(em, "inPath"), InBody: str(em, "inBody"), InCustomResource: str(em, "inCustomResource")})
				}
			}
			verbs = append(verbs, v)
		}
		var ids, asf []string
		for _, f := range res["identifiers"].([]interface{}) {
			ids = append(ids, f.(string))
		}
		for _, f := range res["additionalStatusFields"].([]interface{}) {
			asf = append(asf, f.(string))
		}
		doc, err := NewLibOASParser().Parse([]byte(oas))
		if err != nil {
			t.Fatalf("VOID: %v", err)
		}
		out, err := NewOASSchemaGenerator(doc, DefaultGeneratorConfig(), &ResourceConfig{Verbs: verbs, Identifiers: ids, AdditionalStatusFields: asf}).Generate()
		if err != nil {
			t.Fatalf("VOID: generate: %v", err)
		}
		if err := json.Unmarshal(out.SpecSchema, &spec); err != nil {
			t.Fatalf("VOID: %v", err)
		}
		if err := json.Unmarshal(out.StatusSchema, &status); err != nil {
			t.Fatalf("VOID: %v", err)
		}
		for _, e := range out.GenerationWarnings {
			warnings = append(warnings, e.Error())
		}
		return spec, status, warnings
	}
	t.Fatal("VOID: no RestDefinition with kind Image in the render")
	return nil, nil, nil
}

func gisKeys(m map[string]interface{}) []string {
	var k []string
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return k
}

func TestGlanceImageSpec(t *testing.T) {
	spec, status, warnings := gisGenerate(t, func(s string) string { return s })

	props, _ := spec["properties"].(map[string]interface{})
	// Measured at 0.1.3 (before the update verb), oasgen-provider 1.0.0.
	wantProps := []string{"configurationRef", "container_format", "disk_format", "min_disk", "min_ram", "name", "protected", "tags", "visibility"}
	if got := gisKeys(props); strings.Join(got, ",") != strings.Join(wantProps, ",") {
		t.Errorf("spec properties changed: got %v, want %v", got, wantProps)
	}
	var req []string
	for _, r := range spec["required"].([]interface{}) {
		req = append(req, r.(string))
	}
	sort.Strings(req)
	if strings.Join(req, ",") != "configurationRef,container_format,disk_format,name" {
		t.Errorf("spec.required changed: got %v", req)
	}
	tags, _ := props["tags"].(map[string]interface{})
	if tags["type"] != "array" || tags["uniqueItems"] != true {
		t.Errorf("spec.tags must be a uniqueItems array, got %v", tags)
	}
	if items, _ := tags["items"].(map[string]interface{}); items["type"] != "string" {
		t.Errorf("spec.tags items must be strings, got %v", tags["items"])
	}

	sprops, _ := status["properties"].(map[string]interface{})
	wantStatus := []string{"id", "name", "status"}
	if got := gisKeys(sprops); strings.Join(got, ",") != strings.Join(wantStatus, ",") {
		t.Errorf("status properties changed: got %v, want %v", got, wantStatus)
	}

	// The anchor field and the new verb must not draw a generator warning of their own. The one warning
	// that exists (the `id` path parameter, supplied by a mapping) predates this change.
	for _, w := range warnings {
		if strings.Contains(w, "patch_anchor") || strings.Contains(w, "update") {
			t.Errorf("the update verb draws a generator warning: %s", w)
		}
	}

	// CONTROL: the spec is built from the create body, so removing uniqueItems there must remove it here.
	cspec, _, _ := gisGenerate(t, func(s string) string {
		i := strings.Index(s, "    ImageCreate:")
		j := strings.Index(s[i:], "    ImageUpdate:")
		if i < 0 || j < 0 {
			t.Fatal("CONTROL VOID: ImageCreate / ImageUpdate not found")
		}
		return s[:i] + strings.ReplaceAll(s[i:i+j], "uniqueItems: true", "") + s[i+j:]
	})
	ctags, _ := cspec["properties"].(map[string]interface{})["tags"].(map[string]interface{})
	if _, has := ctags["uniqueItems"]; has {
		t.Errorf("CONTROL: uniqueItems survives its removal from the create body, so the assertion above reads something else")
	}
}
