package secretscan

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type view struct {
	Name   string            `json:"name"`
	Nested map[string]string `json:"nested"`
}

func TestFindLocatesSecretAnywhere(t *testing.T) {
	v := view{Name: "ok", Nested: map[string]string{"x": "prefix-hunter2-suffix"}}
	hits := Find(v, "hunter2", "other")
	require.Len(t, hits, 1)
	assert.Equal(t, 0, hits[0])
}

func TestFindJSONEscapedForm(t *testing.T) {
	sec := `pa"ss<w>rd`
	v := view{Name: sec}
	b, _ := json.Marshal(v)
	require.NotContains(t, string(b), sec, "the raw form is escaped in JSON")
	assert.Equal(t, []int{0}, Find(v, sec), "the escaped form is found")
}

func TestFindRawBytesAndStrings(t *testing.T) {
	assert.Equal(t, []int{0}, Find([]byte("a secret b"), "secret"))
	assert.Equal(t, []int{0}, Find(json.RawMessage(`{"a":"secret"}`), "secret"))
	assert.Equal(t, []int{0}, Find("secret", "secret"))
	assert.Empty(t, Find("clean", "secret"))
}

func TestFindIgnoresEmptyAndErrorsText(t *testing.T) {
	assert.Empty(t, Find(view{Name: "x"}, ""), "an empty secret matches nothing")
	assert.Equal(t, []int{0}, Find(errors.New("auth failed for s3cr3t"), "s3cr3t"), "errors are scanned by text")
}

type fakeTB struct {
	testing.TB
	msgs []string
}

func (f *fakeTB) Helper() {}
func (f *fakeTB) Errorf(format string, args ...any) {
	f.msgs = append(f.msgs, format)
	for _, a := range args {
		if s, ok := a.(string); ok {
			f.msgs = append(f.msgs, s)
		}
	}
}

func TestAssertNoneNeverPrintsTheSecret(t *testing.T) {
	f := &fakeTB{}
	AssertNone(f, view{Name: "topsecretvalue"}, "topsecretvalue")
	require.NotEmpty(t, f.msgs, "a hit fails the test")
	for _, m := range f.msgs {
		assert.False(t, strings.Contains(m, "topsecretvalue"), "the failure message must not echo the secret")
	}
	g := &fakeTB{}
	AssertNone(g, view{Name: "fine"}, "topsecretvalue")
	assert.Empty(t, g.msgs)
}
