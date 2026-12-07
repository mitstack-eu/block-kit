//go:build ignore

package fixtures

import (
	"net/http"
	"os"
	"path/filepath"
)

func serve(w http.ResponseWriter, r *http.Request) {
	// ruleid: go-path-from-a-request
	os.Open(filepath.Join("/srv/files", r.URL.Query().Get("name")))
	// ruleid: go-path-from-a-request
	os.ReadFile("/srv/files/" + r.FormValue("name"))
	// ok: go-path-from-a-request
	os.Open(filepath.Join("/srv/files", filepath.Base(r.URL.Query().Get("name"))))
	// ok: go-path-from-a-request
	os.ReadFile("/srv/files/index.html")
}
