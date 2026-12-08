package locallsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Open sends the editor's buffer, including unsaved content, to its language server.
func (s *Session) Open(ctx context.Context, path string, version int, text string) error {
	uri, err := s.documentURI(path)
	if err != nil {
		return err
	}
	return s.notify(ctx, "textDocument/didOpen", map[string]any{"textDocument": map[string]any{
		"uri": uri, "languageId": DetectLanguage(path), "version": version, "text": text,
	}})
}

func (s *Session) Change(ctx context.Context, path string, version int, text string) error {
	uri, err := s.documentURI(path)
	if err != nil {
		return err
	}
	return s.notify(ctx, "textDocument/didChange", map[string]any{
		"textDocument": map[string]any{"uri": uri, "version": version}, "contentChanges": []map[string]string{{"text": text}},
	})
}

func (s *Session) CloseDocument(ctx context.Context, path string) error {
	uri, err := s.documentURI(path)
	if err != nil {
		return err
	}
	return s.notify(ctx, "textDocument/didClose", map[string]any{"textDocument": map[string]string{"uri": uri}})
}

// Query returns the language server's unchanged LSP result for an authorized document.
func (s *Session) Query(ctx context.Context, method, path string, position Position) (json.RawMessage, error) {
	switch method {
	case "textDocument/hover", "textDocument/definition", "textDocument/completion":
	default:
		return nil, errors.New("unsupported editor query")
	}
	uri, err := s.documentURI(path)
	if err != nil {
		return nil, err
	}
	return s.call(ctx, method, map[string]any{"textDocument": map[string]string{"uri": uri}, "position": position})
}

func (s *Session) documentURI(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("expected an absolute document path")
	}
	language := DetectLanguage(path)
	if language != s.lang && !(s.lang == "cpp" && language == "c") {
		return "", errors.New("document is outside the language server's language family")
	}
	// New unsaved buffers have no file on disk. Resolve their nearest existing
	// ancestor so a symlink cannot grant access to a different project.
	ancestor := path
	for {
		if _, err := os.Lstat(ancestor); err == nil {
			canonical, err := filepath.EvalSymlinks(ancestor)
			if err != nil {
				return "", err
			}
			remainder, err := filepath.Rel(ancestor, path)
			if err != nil {
				return "", err
			}
			resolved := filepath.Join(canonical, remainder)
			if !containsPath(s.project, resolved) {
				return "", errors.New("document path leaves the authorized project")
			}
			return fileURI(resolved), nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return "", errors.New("document has no accessible ancestor")
		}
		ancestor = parent
	}
}
