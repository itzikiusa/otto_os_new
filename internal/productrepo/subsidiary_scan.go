package productrepo

const ProductAttachmentColumns = `id,story_id,workspace_id,filename,mime,size_bytes,sha256,storage_path,kind,source,meta_json,created_by,created_at,updated_at`

func scanProductAttachment(row rowScanner, label string) (v ProductAttachment, e error) {
	var created_at string
	var updated_at string
	e = row.Scan(&v.ID, &v.StoryID, &v.WorkspaceID, &v.Filename, &v.Mime, &v.SizeBytes, &v.SHA256, &v.StoragePath, &v.Kind, &v.Source, &v.MetaJSON, &v.CreatedBy, &created_at, &updated_at)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(created_at)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(updated_at)
	if e != nil {
		return v, e
	}
	return
}

const MockupAnnotationColumns = `id,attachment_id,story_id,workspace_id,x_pct,y_pct,body,resolved,author_id,created_at,updated_at`

func scanMockupAnnotation(row rowScanner, label string) (v MockupAnnotation, e error) {
	var resolved int64
	var created_at string
	var updated_at string
	e = row.Scan(&v.ID, &v.AttachmentID, &v.StoryID, &v.WorkspaceID, &v.XPct, &v.YPct, &v.Body, &resolved, &v.AuthorID, &created_at, &updated_at)
	if e != nil {
		return v, dbError(label, e)
	}
	v.Resolved = resolved != 0
	v.CreatedAt, e = timestamp(created_at)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(updated_at)
	if e != nil {
		return v, e
	}
	return
}

const DiscoveryRunColumns = `id,story_id,workspace_id,swarm_id,project_id,status,brief_md,report_md,created_by,created_at,updated_at`

func scanDiscoveryRun(row rowScanner, label string) (v DiscoveryRun, e error) {
	var created_at string
	var updated_at string
	e = row.Scan(&v.ID, &v.StoryID, &v.WorkspaceID, &v.SwarmID, &v.ProjectID, &v.Status, &v.BriefMD, &v.ReportMD, &v.CreatedBy, &created_at, &updated_at)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(created_at)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(updated_at)
	if e != nil {
		return v, e
	}
	return
}

const RefinementThreadColumns = `id,story_id,workspace_id,discovery_run_id,cwd,title,status,model,created_by,created_at,updated_at`

func scanRefinementThread(row rowScanner, label string) (v RefinementThread, e error) {
	var created_at string
	var updated_at string
	e = row.Scan(&v.ID, &v.StoryID, &v.WorkspaceID, &v.DiscoveryRunID, &v.CWD, &v.Title, &v.Status, &v.Model, &v.CreatedBy, &created_at, &updated_at)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(created_at)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(updated_at)
	if e != nil {
		return v, e
	}
	return
}

const RefinementMessageColumns = `id,thread_id,role,body,meta_json,created_at`

func scanRefinementMessage(row rowScanner, label string) (v RefinementMessage, e error) {
	var created_at string
	e = row.Scan(&v.ID, &v.ThreadID, &v.Role, &v.Body, &v.MetaJSON, &created_at)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(created_at)
	if e != nil {
		return v, e
	}
	return
}

const DiscoveryChatColumns = `id,story_id,workspace_id,cwd,title,status,model,session_id,created_by,created_at,updated_at`

func scanDiscoveryChat(row rowScanner, label string) (v DiscoveryChat, e error) {
	var created_at string
	var updated_at string
	e = row.Scan(&v.ID, &v.StoryID, &v.WorkspaceID, &v.CWD, &v.Title, &v.Status, &v.Model, &v.SessionID, &v.CreatedBy, &created_at, &updated_at)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(created_at)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(updated_at)
	if e != nil {
		return v, e
	}
	return
}

const DiscoveryChatMessageColumns = `id,chat_id,role,body,actions_json,meta_json,created_at`

func scanDiscoveryChatMessage(row rowScanner, label string) (v DiscoveryChatMessage, e error) {
	var created_at string
	e = row.Scan(&v.ID, &v.ChatID, &v.Role, &v.Body, &v.ActionsJSON, &v.MetaJSON, &created_at)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(created_at)
	if e != nil {
		return v, e
	}
	return
}
