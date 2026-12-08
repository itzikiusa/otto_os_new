package daemon

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"

	"github.com/gin-gonic/gin"

	"otto/internal/core"
	"otto/internal/telemetryrequest"
)

func init() {
	// Gin's mode is global. Set the quiet daemon default once, before any
	// concurrent New calls, while respecting an explicit GIN_MODE override.
	if os.Getenv(gin.EnvGinMode) == "" {
		gin.SetMode(gin.ReleaseMode)
	}
}

func newRouter() *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if captureGinTemplateProbe(c) {
			return
		}
		telemetryrequest.SelectedRoute(c.Request, originalSelectedTemplate(c.FullPath()))
		c.Next()
	})
	r.RedirectTrailingSlash = false
	r.RedirectFixedPath = false
	r.RemoveExtraSlash = false
	r.UseEscapedPath = true
	r.HandleMethodNotAllowed = true
	r.ForwardedByClientIP = false
	_ = r.SetTrustedProxies(nil)
	r.GET("/api/v1/health", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	// Axum's GET router serves HEAD with an empty body too; Gin requires it
	// to be registered explicitly.
	r.HEAD("/api/v1/health", func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		// Axum sets representation length before dropping the HEAD body.
		c.Header("Content-Length", "11")
		c.Status(http.StatusOK)
	})
	r.NoMethod(func(c *gin.Context) {
		telemetryrequest.SelectedRoute(c.Request, originalSelectedTemplate(ginMethodTemplate(r, c)))
		c.Header("Allow", "GET,HEAD")
		c.Status(http.StatusMethodNotAllowed)
		c.Writer.WriteHeaderNow()
	})
	r.NoRoute(func(c *gin.Context) {
		// API/WS fallback mirrors spa.rs. UI assets are not installed yet;
		// non-API paths deliberately return 404 instead of a fake application.
		c.JSON(http.StatusNotFound, core.Problem{Code: "not_found", Message: "no such route: " + c.Request.URL.EscapedPath()})
	})
	return r
}

// WriteProblem writes exactly the core domain status and two-field body. Unlike
// json.Encoder.Encode it does not append a newline to the source JSON response.
func WriteProblem(w http.ResponseWriter, err error) {
	status, problem := core.AsProblem(err)
	body, _ := json.Marshal(problem) // Both fields are strings, so marshaling cannot fail.
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
