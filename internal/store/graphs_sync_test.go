package store_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/graph"
	"sixtopia.net/ticktrace/internal/store"
)

// The store repeats the graph type identifiers (internal/graph imports the
// store, so it cannot be imported back); this keeps them in step.
func TestGraphTypesMatchRenderer(t *testing.T) {
	var want []string
	for _, ty := range graph.Types {
		want = append(want, string(ty))
	}
	require.Equal(t, want, store.GraphTypes)
}
