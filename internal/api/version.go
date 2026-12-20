package api

import (
	"context"
	"net/http"

	"github.com/angelia-dev/angelia/internal/buildinfo"
)

// GET /v1/version: the instance's build (story #311, spec docs/api.md
// decision 62). It says nothing about the configuration or the host.

// serverVersionJSON is the ServerVersion schema.
type serverVersionJSON struct {
	Version   string     `json:"version"`
	Commit    *string    `json:"commit"`
	BuiltAt   *timestamp `json:"built_at"`
	GoVersion string     `json:"go_version"`
}

// GetVersion implements StrictServerInterface.
func (s *Server) GetVersion(_ context.Context, _ GetVersionRequestObject) (GetVersionResponseObject, error) {
	b := s.opts.Build
	return jsonOK(serverVersionJSON{
		Version: b.Version, Commit: orNull(b.Commit), BuiltAt: ts(b.BuiltAt), GoVersion: b.GoVersion,
	}), nil
}

func (r response) VisitGetVersionResponse(w http.ResponseWriter) error { return r.write(w) }

// defaultBuild is Options.Build when the caller left it empty.
func defaultBuild(b buildinfo.Info) buildinfo.Info {
	if b.Version == "" {
		return buildinfo.Read()
	}
	return b
}
