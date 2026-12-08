package daemon

var connectionImportRoutes = []authRoute{
	{"/api/v1/workspaces/:id/connections/import/sources", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:id/connections/import/scan", []string{"POST"}},
	{"/api/v1/workspaces/:id/connections/import/create", []string{"POST"}},
}
