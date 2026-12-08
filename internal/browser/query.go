package browser

import (
	"context"
	"fmt"
)

// QueryService validates with the same upstream query parser before any page
// fetch. Routes separately own source check_selector wording and selector cap.
type QueryService struct {
	service *Service
	parser  *ParserExtractor
}

func NewQueryService(service *Service, parser *ParserExtractor) (*QueryService, error) {
	if service == nil || parser == nil {
		return nil, fmt.Errorf("browser: service and query parser are required")
	}
	return &QueryService{service, parser}, nil
}
func (q *QueryService) Query(ctx context.Context, url, selector string) ([]MatchedNode, error) {
	if _, err := q.parser.Query(ctx, "", selector); err != nil {
		return nil, err
	}
	page, err := q.service.Page(ctx, url)
	if err != nil {
		return nil, err
	}
	return q.parser.Query(ctx, page.HTML, selector)
}
func (q *QueryService) QueryShared(ctx context.Context, scope, url, selector string, fresh bool) ([]MatchedNode, error) {
	if _, err := q.parser.Query(ctx, "", selector); err != nil {
		return nil, err
	}
	page, err := q.service.PageShared(ctx, scope, url, fresh)
	if err != nil {
		return nil, err
	}
	return q.parser.Query(ctx, page.HTML, selector)
}
