package awshttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/aws/normalize"
	"otto/internal/events"
	"otto/internal/httpjson"
)

var confirmSchema = httpjson.Schema{Name: "ConfirmReq", Fields: []httpjson.Field{stringField("confirm_id", false)}}
var importSchema = httpjson.Schema{Name: "ImportReq", Fields: []httpjson.Field{stringField("cluster_name_override", false), stringField("default_namespace", false)}}

func regionalList[T any](ctx context.Context, h *Handler, row aws.AccountRow, service string, q any, key string, call func(context.Context, string) ([]T, error)) (any, error) {
	return h.o.Service.CachedAllRegions(ctx, aws.AllRegionKey(row.ID, service, q), func(ctx context.Context) (any, error) {
		regions, e := h.o.Service.EnabledRegions(ctx, row)
		if e != nil {
			return nil, e
		}
		values, errs, e := aws.FanOut(ctx, regions, call)
		if e != nil {
			return nil, e
		}
		out := []any{}
		for _, regional := range values {
			for _, value := range regional.Value {
				raw, e := json.Marshal(value)
				if e != nil {
					return nil, e
				}
				v, e := aws.ParseStdout(string(raw))
				if e != nil {
					return nil, e
				}
				obj := v.(map[string]any)
				obj["region"] = regional.Region
				out = append(out, obj)
			}
		}
		return map[string]any{key: out, "region_errors": errs}, nil
	})
}
func (h *Handler) ec2List(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region", "state", "q")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "ec2_view", nil)
	if !ok {
		return
	}
	request := normalize.EC2Query{Region: q.str("region"), State: q.str("state"), Q: q.str("q")}
	if aws.IsAllRegions(request.Region) {
		v, e := regionalList(r.Context(), h, row, "ec2", request, "instances", func(ctx context.Context, region string) ([]normalize.EC2Instance, error) {
			request := request
			request.Region = &region
			v, e := h.o.Service.ListEC2(ctx, row, request)
			return v.Instances, e
		})
		reply(w, r, v, e)
		return
	}
	v, e := h.o.Service.ListEC2WithProjector(r.Context(), row, request, h.o.EC2ListProjector)
	reply(w, r, v, e)
}
func (h *Handler) ec2Detail(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "ec2_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.DescribeEC2(r.Context(), row, p["instance_id"], q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) ec2Power(action normalize.PowerAction) func(http.ResponseWriter, *http.Request, auth.Context, map[string]string) {
	return func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		q, ok := query(w, r, "region")
		if !ok {
			return
		}
		req, ok := decode[struct {
			ConfirmID *string `json:"confirm_id"`
		}](w, r, confirmSchema, true)
		if !ok {
			return
		}
		row, ok := h.account(w, r, a, p["id"], "ec2_"+action.String(), nil)
		if !ok {
			return
		}
		v, e := h.o.Service.PowerEC2(r.Context(), row, p["instance_id"], action, req.ConfirmID, q.str("region"))
		if e != nil {
			problem(w, r, e)
			return
		}
		h.o.Service.InvalidateRegions(p["id"])
		h.audit(r, a, "aws.ec2."+action.String(), p["instance_id"], map[string]any{"account_id": p["id"], "region": q.str("region"), "previous_state": v.PreviousState, "current_state": v.CurrentState})
		writeJSON(w, r, 200, v)
	}
}
func (h *Handler) rdsList(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region", "q")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "rds_view", nil)
	if !ok {
		return
	}
	request := normalize.RDSQuery{Region: q.str("region"), Q: q.str("q")}
	if aws.IsAllRegions(request.Region) {
		v, e := regionalList(r.Context(), h, row, "rds", request, "instances", func(ctx context.Context, region string) ([]normalize.RDSInstance, error) {
			request := request
			request.Region = &region
			v, e := h.o.Service.ListRDS(ctx, row, request)
			return v.Instances, e
		})
		reply(w, r, v, e)
		return
	}
	v, e := h.o.Service.ListRDS(r.Context(), row, request)
	reply(w, r, v, e)
}
func (h *Handler) rdsDetail(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "rds_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.DescribeRDS(r.Context(), row, p["identifier"], q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) eksList(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "eks_view", nil)
	if !ok {
		return
	}
	if aws.IsAllRegions(q.str("region")) {
		v, e := regionalList(r.Context(), h, row, "eks", q, "clusters", func(ctx context.Context, region string) ([]normalize.EKSCluster, error) {
			v, e := h.o.Service.ListEKS(ctx, row, &region)
			return v.Clusters, e
		})
		reply(w, r, v, e)
		return
	}
	q, ok = query(w, r, "region", "max", "token")
	if !ok {
		return
	}
	if len(q) == 0 {
		v, e := h.o.Service.ListEKS(r.Context(), row, nil)
		reply(w, r, v, e)
		return
	}
	max, ok := q.u32(w, "max")
	if !ok {
		return
	}
	v, e := h.o.Service.ListEKSPaged(r.Context(), row, normalize.EKSClustersQuery{
		Region: q.str("region"), Token: q.str("token"), Max: max,
	})
	reply(w, r, v, e)
}
func (h *Handler) eksDetail(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "eks_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.DescribeEKS(r.Context(), row, p["name"], q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) eksImport(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	req, ok := decode[aws.EKSImportRequest](w, r, importSchema, true)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "eks_import", nil)
	if !ok {
		return
	}
	if e := access.NewGrantsRepo(h.o.Store).CheckGlobal(r.Context(), a.EffectiveUser, access.Kubernetes, access.Admin, "importing an EKS kubeconfig creates a Kubernetes cluster entry — requires kubernetes:Admin"); e != nil {
		problem(w, r, e)
		return
	}
	v, e := h.o.Service.ImportEKS(r.Context(), row, p["name"], req, q.str("region"), a.EffectiveUser.ID)
	if e != nil {
		problem(w, r, e)
		return
	}
	h.audit(r, a, "aws.eks.import_kubeconfig", p["name"], map[string]any{"account_id": p["id"], "cluster_id": v.ID, "kubeconfig_path": v.KubeconfigPath})
	_, _ = h.o.Events.Publish(&events.K8sClusterUpdated{ClusterID: v.ID, Deleted: false})
	writeJSON(w, r, 201, v)
}
