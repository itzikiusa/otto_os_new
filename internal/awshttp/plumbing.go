package awshttp

import (
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/aws/install"
)

func (h *Handler) status(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	status := h.o.Installer.Status(r.Context())
	writeJSON(w, r, 200, struct {
		install.Status
		CLI aws.CLIStats `json:"cli"`
	}{status, h.o.Service.CLIStats()})
}
func (h *Handler) installCLI(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	writeJSON(w, r, 202, h.o.Installer.Start())
}
func (h *Handler) discover(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	if e := aws.RequireSetupAuthority(r.Context(), a.EffectiveUser); e != nil {
		problem(w, r, e)
		return
	}
	env := h.o.Env
	if env == nil {
		env = os.Environ()
	}
	config, creds := aws.DiscoveryPaths(h.o.Home, env)
	writeJSON(w, r, 200, aws.DiscoverResponse{Profiles: aws.DiscoverFiles(config, creds)})
}

type Region struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

func (h *Handler) regions(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	writeJSON(w, r, 200, struct {
		Regions []Region `json:"regions"`
	}{commercialRegions})
}

var commercialRegions = []Region{
	{"us-east-1", "US East (N. Virginia)"},
	{"us-east-2", "US East (Ohio)"},
	{"us-west-1", "US West (N. California)"},
	{"us-west-2", "US West (Oregon)"},
	{"af-south-1", "Africa (Cape Town)"},
	{"ap-east-1", "Asia Pacific (Hong Kong)"},
	{"ap-south-1", "Asia Pacific (Mumbai)"},
	{"ap-south-2", "Asia Pacific (Hyderabad)"},
	{"ap-southeast-1", "Asia Pacific (Singapore)"},
	{"ap-southeast-2", "Asia Pacific (Sydney)"},
	{"ap-southeast-3", "Asia Pacific (Jakarta)"},
	{"ap-southeast-4", "Asia Pacific (Melbourne)"},
	{"ap-southeast-5", "Asia Pacific (Malaysia)"},
	{"ap-northeast-1", "Asia Pacific (Tokyo)"},
	{"ap-northeast-2", "Asia Pacific (Seoul)"},
	{"ap-northeast-3", "Asia Pacific (Osaka)"},
	{"ca-central-1", "Canada (Central)"},
	{"ca-west-1", "Canada West (Calgary)"},
	{"eu-central-1", "Europe (Frankfurt)"},
	{"eu-central-2", "Europe (Zurich)"},
	{"eu-west-1", "Europe (Ireland)"},
	{"eu-west-2", "Europe (London)"},
	{"eu-west-3", "Europe (Paris)"},
	{"eu-north-1", "Europe (Stockholm)"},
	{"eu-south-1", "Europe (Milan)"},
	{"eu-south-2", "Europe (Spain)"},
	{"il-central-1", "Israel (Tel Aviv)"},
	{"me-south-1", "Middle East (Bahrain)"},
	{"me-central-1", "Middle East (UAE)"},
	{"sa-east-1", "South America (São Paulo)"},
	{"us-gov-east-1", "AWS GovCloud (US-East)"},
	{"us-gov-west-1", "AWS GovCloud (US-West)"},
}
