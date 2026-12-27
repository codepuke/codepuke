package content_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/codepuke/codepuke/internal/content"
)

func TestKrokiMermaid(t *testing.T) {
	t.Parallel()

	t.Run("renders and scopes the container id", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "/svg", r.URL.Path)
			body, _ := io.ReadAll(r.Body)
			require.Equal(t, "graph TD; A-->B;", string(body))
			io.WriteString(w, `<svg id="container"><style>#container{fill:red}</style></svg>`)
		}))
		t.Cleanup(srv.Close)

		k := content.NewKrokiMermaid(srv.URL)
		svg, err := k.RenderSVG(t.Context(), []byte("graph TD; A-->B;"))
		require.NoError(t, err)
		assert.NotContains(t, string(svg), "container")
		assert.Regexp(t, `id="mermaid-[0-9a-f]{12}"`, string(svg))
		assert.Regexp(t, `#mermaid-[0-9a-f]{12}\{fill:red\}`, string(svg))
	})

	// testdata/kroki-flowchart.svg is trimmed from a real kroki-mermaid
	// flowchart: ids prefixed "container-" and "container_", a
	// "label-container" class, and edges whose arrowheads are markers
	// referenced as url(#container_...).
	t.Run("every reference resolves inside its own diagram", func(t *testing.T) {
		t.Parallel()
		fixture, err := os.ReadFile("testdata/kroki-flowchart.svg")
		require.NoError(t, err)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write(fixture)
		}))
		t.Cleanup(srv.Close)

		k := content.NewKrokiMermaid(srv.URL)
		first, err := k.RenderSVG(t.Context(), []byte("flowchart LR; A-->B"))
		require.NoError(t, err)
		second, err := k.RenderSVG(t.Context(), []byte("flowchart LR; C-->D"))
		require.NoError(t, err)

		ids := svgIDs(string(first))
		refs := regexp.MustCompile(`url\(#([^)]+)\)`).FindAllStringSubmatch(string(first), -1)
		require.NotEmpty(t, refs)
		for _, ref := range refs {
			assert.Contains(t, ids, ref[1], "url(#%s) names no id in the diagram", ref[1])
		}
		for id := range ids {
			assert.False(t, strings.HasPrefix(id, "container"), "id %q kept the shared prefix", id)
		}
		assert.Contains(t, string(first), `class="basic label-container"`, "classes are not ids")

		for id := range svgIDs(string(second)) {
			assert.NotContains(t, ids, id, "two diagrams on one page share id %q", id)
		}
	})

	t.Run("caches by source hash", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			io.WriteString(w, `<svg id="container"></svg>`)
		}))
		t.Cleanup(srv.Close)

		k := content.NewKrokiMermaid(srv.URL)
		_, err := k.RenderSVG(t.Context(), []byte("graph TD; A-->B;"))
		require.NoError(t, err)
		_, err = k.RenderSVG(t.Context(), []byte("graph TD; A-->B;"))
		require.NoError(t, err)
		assert.Equal(t, int32(1), calls.Load())
	})

	t.Run("non-200 surfaces the sidecar error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"error":{"message":"No diagram type detected"}}`, http.StatusBadRequest)
		}))
		t.Cleanup(srv.Close)

		k := content.NewKrokiMermaid(srv.URL)
		_, err := k.RenderSVG(t.Context(), []byte("not a diagram"))
		require.ErrorContains(t, err, "status 400")
		require.ErrorContains(t, err, "No diagram type detected")
	})

	t.Run("ready reflects reachability", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		k := content.NewKrokiMermaid(srv.URL)
		require.NoError(t, k.Ready(t.Context()))
		srv.Close()
		require.Error(t, k.Ready(t.Context()))
	})
}

func svgIDs(svg string) map[string]bool {
	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(`\sid="([^"]+)"`).FindAllStringSubmatch(svg, -1) {
		ids[m[1]] = true
	}
	return ids
}
