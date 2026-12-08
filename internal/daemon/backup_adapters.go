package daemon

// BackupAdapters captures host execution facts. It does not replace any
// service, authorization decision, credential store or repository.
type BackupAdapters struct {
	GitBinary   string
	Environment []string
}

func cloneBackupAdapters(in *BackupAdapters) *BackupAdapters {
	if in == nil {
		return nil
	}
	out := *in
	if in.Environment != nil {
		out.Environment = append([]string{}, in.Environment...)
	}
	return &out
}
