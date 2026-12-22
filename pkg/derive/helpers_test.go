package derive

import (
	"encoding/json"
	"strings"
	"testing"
)

// doc returns a networkd document with its spec given in JSON. Numbers stay exact.
func doc(t testing.TB, kind, name, spec string) any {
	t.Helper()
	return withSpec(t, "networkd.chalkos.dev/v1alpha1", kind, name, spec)
}

// routerDoc returns a document of a router kind with its spec given in JSON. Numbers stay exact.
func routerDoc(t testing.TB, kind, name, spec string) any {
	t.Helper()
	return withSpec(t, Group+"/v1alpha1", kind, name, spec)
}

func withSpec(t testing.TB, apiVersion, kind, name, spec string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(spec))
	dec.UseNumber()
	var s any
	if err := dec.Decode(&s); err != nil {
		t.Fatal(err)
	}
	return map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": map[string]any{"name": name}, "spec": s}
}

// inputOf returns a renderer's input with the documents by kind.
func inputOf(docs map[string][]any) Input {
	return Input{Documents: docs}
}

// refusedOrGuarded expects Build to fail on docs with an error that contains want. The error is
// either a refusal as chalkd reports it, or an internal error, which starts with "internal error:
// ".
func refusedOrGuarded(t *testing.T, docs map[string][]any, want string) {
	t.Helper()
	if _, err := Build(inputOf(docs)); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}
