package locallsp

import "strings"

// DetectLanguage returns the frozen IDE language ID for a file path or URI.
func DetectLanguage(path string) string {
	trimmed := strings.TrimSpace(path)
	lower := asciiLower(trimmed)
	if strings.HasPrefix(lower, "jdt://") {
		return "java"
	}
	clean := path
	for _, scheme := range []string{"file://", "jar:", "zipfile:", "ssh://"} {
		if strings.HasPrefix(lower, scheme) {
			clean = trimmed
			if index := strings.IndexAny(clean, "?#"); index >= 0 {
				clean = clean[:index]
			}
			break
		}
	}
	base := clean[strings.LastIndexByte(clean, '/')+1:]
	if strings.HasPrefix(base, "Dockerfile.") {
		return "dockerfile"
	}
	switch base {
	case "Makefile", "GNUmakefile", "makefile":
		return "makefile"
	case "CMakeLists.txt":
		return "cmake"
	case "meson.build", "meson.options", "meson_options.txt":
		return "meson"
	case "Dockerfile":
		return "dockerfile"
	case "Jenkinsfile":
		return "jenkinsfile"
	case "Podfile", "Fastfile", "Appfile", "Matchfile":
		return "ruby"
	case ".bashrc", ".bash_profile", ".zshrc", ".zshenv", ".zprofile":
		return "shell"
	}
	index := strings.LastIndexByte(base, '.')
	if index < 0 {
		return ""
	}
	switch asciiLower(base[index+1:]) {
	case "rs":
		return "rust"
	case "zig", "zon":
		return "zig"
	case "go":
		return "go"
	case "java", "class":
		return "java"
	case "py", "pyi":
		return "python"
	case "ipynb":
		return "notebook"
	case "ts", "tsx", "mts", "cts":
		return "typescript"
	case "js", "jsx", "mjs", "cjs":
		return "javascript"
	case "kt", "kts":
		return "kotlin"
	case "swift":
		return "swift"
	case "dart":
		return "dart"
	case "m", "mm":
		return "objc"
	case "c", "h":
		return "c"
	case "cc", "cpp", "cxx", "c++", "hpp", "hxx", "hh", "h++", "inl", "ipp", "tpp", "ixx", "cppm", "cu", "cuh":
		return "cpp"
	case "cmake":
		return "cmake"
	case "cs", "csx", "razor", "cshtml":
		return "csharp"
	case "fs", "fsx", "fsi":
		return "fsharp"
	case "sln":
		return "ini"
	case "slnx", "csproj", "fsproj", "vbproj", "props", "targets", "nuspec":
		return "xml"
	case "rb", "podspec":
		return "ruby"
	case "php":
		return "php"
	case "sql":
		return "sql"
	case "json", "jsonc", "arb", "uproject", "uplugin":
		return "json"
	case "jsonl", "ndjson":
		return "jsonl"
	case "csv":
		return "csv"
	case "tsv":
		return "tsv"
	case "yml", "yaml":
		return "yaml"
	case "toml":
		return "toml"
	case "html", "htm":
		return "html"
	case "svelte":
		return "svelte"
	case "vue":
		return "vue"
	case "xml", "svg", "plist", "storyboard", "xib":
		return "xml"
	case "css":
		return "css"
	case "scss", "less":
		return "scss"
	case "md", "markdown":
		return "markdown"
	case "sh", "bash", "zsh", "ksh", "bats":
		return "shell"
	case "proto":
		return "protobuf"
	case "graphql", "gql":
		return "graphql"
	case "gradle", "groovy":
		return "groovy"
	case "jenkinsfile":
		return "jenkinsfile"
	case "xcconfig":
		return "ini"
	default:
		return ""
	}
}

func asciiLower(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, text)
}
