package product

import "otto/internal/serdejson"

// These schemas expose the same source DTO visitor used by direct service and
// workflow calls. Returned containers are caller-owned, including nested review
// fields; an HTTP adapter cannot mutate the process-wide publication contract.
func PublishAsStoryRequestSchema() serdejson.Schema { return publicationSchemaCopy(publishStorySchema) }
func PublishAsRFCRequestSchema() serdejson.Schema   { return publicationSchemaCopy(publishRFCSchema) }
func publicationSchemaCopy(s serdejson.Schema) serdejson.Schema {
	s.Fields = append([]serdejson.Field(nil), s.Fields...)
	review := reviewedContentSchema
	review.Fields = append([]serdejson.Field(nil), review.Fields...)
	s.Fields[1].Schema = &review
	return s
}
