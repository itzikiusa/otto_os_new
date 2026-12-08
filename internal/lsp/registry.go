package lsp

import (
	"os"
	"path/filepath"
	"strings"
)

type Definition struct {
	Lang, Command, Fallback        string
	Args, FallbackArgs, Extensions []string
	InstallCommand                 *string
}
type Resolved struct {
	Lang           string   `json:"lang"`
	Available      bool     `json:"available"`
	Command        string   `json:"command"`
	InstallCommand *string  `json:"install_command"`
	Args           []string `json:"-"`
	Extensions     []string `json:"-"`
}

func strptr(s string) *string { return &s }

var definitions = []Definition{
	{Lang: "go", Command: "gopls", Args: []string{}, Fallback: "", FallbackArgs: []string{}, Extensions: []string{".go"}, InstallCommand: strptr("go install golang.org/x/tools/gopls@latest")},
	{Lang: "python", Command: "pyright-langserver", Args: []string{"--stdio"}, Fallback: "pylsp", FallbackArgs: []string{}, Extensions: []string{".py"}, InstallCommand: strptr("npm install -g pyright")},
	{Lang: "typescript", Command: "typescript-language-server", Args: []string{"--stdio"}, Fallback: "", FallbackArgs: []string{}, Extensions: []string{".ts", ".tsx", ".mts", ".cts"}, InstallCommand: strptr("npm install -g typescript-language-server")},
	{Lang: "javascript", Command: "typescript-language-server", Args: []string{"--stdio"}, Fallback: "", FallbackArgs: []string{}, Extensions: []string{".js", ".jsx", ".mjs", ".cjs"}, InstallCommand: strptr("npm install -g typescript-language-server")},
	{Lang: "css", Command: "vscode-css-language-server", Args: []string{"--stdio"}, Fallback: "css-languageserver", FallbackArgs: []string{"--stdio"}, Extensions: []string{".css", ".scss", ".less"}, InstallCommand: strptr("npm install -g vscode-langservers-extracted")},
	{Lang: "html", Command: "vscode-html-language-server", Args: []string{"--stdio"}, Fallback: "html-languageserver", FallbackArgs: []string{"--stdio"}, Extensions: []string{".html", ".htm"}, InstallCommand: strptr("npm install -g vscode-langservers-extracted")},
	{Lang: "java", Command: "jdtls", Args: []string{}, Fallback: "", FallbackArgs: []string{}, Extensions: []string{".java"}, InstallCommand: nil},
	{Lang: "markdown", Command: "marksman", Args: []string{"server"}, Fallback: "", FallbackArgs: []string{}, Extensions: []string{".md", ".markdown"}, InstallCommand: strptr("brew install marksman")},
	{Lang: "json", Command: "vscode-json-language-server", Args: []string{"--stdio"}, Fallback: "", FallbackArgs: []string{}, Extensions: []string{".json", ".jsonc"}, InstallCommand: strptr("npm install -g vscode-langservers-extracted")},
	{Lang: "rust", Command: "rust-analyzer", Args: []string{}, Fallback: "", FallbackArgs: []string{}, Extensions: []string{".rs"}, InstallCommand: strptr("rustup component add rust-analyzer")},
}

type Registry struct{ environment []string }

func NewRegistry(environment []string) *Registry {
	return &Registry{environment: append([]string{}, environment...)}
}
func (r *Registry) which(cmd string) string {
	path := ""
	for _, entry := range r.environment {
		if key, value, ok := strings.Cut(entry, "="); ok && key == "PATH" {
			path = value
		}
	}
	for _, dir := range strings.Split(path, ":") {
		candidate := filepath.Join(dir, cmd)
		if info, e := os.Stat(candidate); e == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}
func (r *Registry) DetectAll() []Resolved {
	out := make([]Resolved, 0, len(definitions))
	for _, d := range definitions {
		x := Resolved{Lang: d.Lang, Command: d.Command, InstallCommand: d.InstallCommand, Args: append([]string{}, d.Args...), Extensions: append([]string{}, d.Extensions...)}
		if cmd := r.which(d.Command); cmd != "" {
			x.Command = cmd
			x.Available = true
		} else if d.Fallback != "" {
			if cmd = r.which(d.Fallback); cmd != "" {
				x.Command = cmd
				x.Available = true
				x.Args = append([]string{}, d.FallbackArgs...)
			}
		}
		if x.InstallCommand != nil {
			s := *x.InstallCommand
			x.InstallCommand = &s
		}
		out = append(out, x)
	}
	return out
}
func (r *Registry) Resolve(lang string) (Resolved, bool) {
	for _, x := range r.DetectAll() {
		if x.Lang == lang {
			return x, true
		}
	}
	return Resolved{}, false
}
