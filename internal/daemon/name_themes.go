package daemon

var nameThemeRoutes = []authRoute{
	{"/api/v1/name-themes", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/name-themes/active", []string{"PUT"}},
	{"/api/v1/name-themes/:id", []string{"PUT", "DELETE"}},
}
