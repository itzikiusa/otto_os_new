package bundledskills

import (
	"errors"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/skills"
)

type InstallState struct {
	Kind               string
	Installed, Bundled uint32
}
type View struct {
	Name             string  `json:"name"`
	Category         string  `json:"category"`
	Version          uint32  `json:"version"`
	Description      string  `json:"description"`
	InstalledVersion *uint32 `json:"installed_version"`
	State            string  `json:"state"`
	UpdateAvailable  bool    `json:"update_available"`
}
type Content struct {
	Name        string                    `json:"name"`
	Category    string                    `json:"category"`
	Version     uint32                    `json:"version"`
	Description string                    `json:"description"`
	Body        string                    `json:"body"`
	Files       []contextengine.SkillFile `json:"files"`
}
type InstallResult struct {
	Name       string   `json:"name"`
	Installed  bool     `json:"installed"`
	BackedUp   bool     `json:"backed_up"`
	BackupPath *string  `json:"backup_path"`
	UserOwned  []string `json:"user_owned,omitempty"`
}
type InstallFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}
type InstallAllResult struct {
	Installed []string         `json:"installed"`
	BackedUp  []string         `json:"backed_up"`
	Skipped   []string         `json:"skipped"`
	Failed    []InstallFailure `json:"failed"`
	UserOwned []string         `json:"user_owned"`
}

// Service borrows the application's actual library. The explicit provider dirs
// are captured once by the host; construction never reads or writes them.
type Service struct {
	library   *contextengine.Library
	providers []string
}

func New(library *contextengine.Library, providerDirs []string) (*Service, error) {
	if library == nil {
		return nil, errors.New("bundledskills: actual context library required")
	}
	return &Service{library: library, providers: append([]string{}, providerDirs...)}, nil
}
func (s *Service) Library() *contextengine.Library { return s.library }
func State(library *contextengine.Library, name string) *InstallState {
	b := skills.BundledVersion(name)
	if b == nil {
		return nil
	}
	out := &InstallState{Kind: "not_installed", Bundled: *b}
	i := skills.InstalledVersion(library.Root, name)
	if i == nil {
		return out
	}
	out.Installed = *i
	switch {
	case *i == *b:
		out.Kind = "up_to_date"
	case *i < *b:
		out.Kind = "update_available"
	default:
		out.Kind = "ahead"
	}
	return out
}
func (s *Service) List() []View {
	out := []View{}
	for _, b := range skills.ListBundled() {
		st := State(s.library, b.Name)
		v := View{Name: b.Name, Category: b.Category, Version: b.Version, Description: b.Description, State: "not_installed"}
		if st != nil {
			v.State = st.Kind
			if st.Kind == "update_available" || st.Kind == "ahead" {
				n := st.Installed
				v.InstalledVersion = &n
			}
			v.UpdateAvailable = st.Kind == "update_available"
		}
		out = append(out, v)
	}
	return out
}
func (s *Service) Get(name string) (Content, error) {
	var meta *skills.BundledSkill
	for _, b := range skills.ListBundled() {
		if b.Name == name {
			v := b
			meta = &v
			break
		}
	}
	if meta == nil {
		return Content{}, core.Error{Kind: core.NotFound, Detail: "bundled skill '" + name + "'"}
	}
	body, _ := skills.BundledBody(name)
	files := []contextengine.SkillFile{}
	for _, p := range skills.BundledFiles(name) {
		text, ok := skills.BundledFile(name, p)
		var n uint64
		if ok {
			n = uint64(len(text))
		}
		files = append(files, contextengine.SkillFile{Path: p, Size: n, Binary: false})
	}
	return Content{meta.Name, meta.Category, meta.Version, meta.Description, body, files}, nil
}
