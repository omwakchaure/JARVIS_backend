package handlers

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/connectors"
	"jarvis/backend/internal/jobfit"
)

// FindJobsForResume searches the job feeds with queries built from the resume itself.
// Feeds with a monthly quota only run for the first query.
func (h Handler) FindJobsForResume(c *gin.Context) {
	if !h.requireDB(c) {
		return
	}
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in struct {
		Location string `json:"location"`
	}
	_ = c.ShouldBindJSON(&in) // the body is optional
	location := strings.TrimSpace(in.Location)
	if location == "" {
		location = "India"
	}
	r, _, ok := h.loadResume(c, id)
	if !ok {
		return
	}
	var free []string
	for _, f := range h.Fetcher.Feeds() {
		if f.Enabled && !f.NeedsKey {
			free = append(free, f.ID)
		}
	}
	queries := jobfit.NewProfile(*r.TextContent, r.ResumeType).SearchQueries()
	found, added := 0, 0
	problems := map[string]string{}
	for i, q := range queries {
		var sources []string // every enabled feed
		if i > 0 {
			sources = free
		}
		out := h.runSearch(c.Request.Context(), connectors.Query{Keywords: q, Location: location}, sources, nil)
		found += out.JobsFound
		added += out.NewJobs
		for _, res := range out.Results {
			if res.Error != "" {
				problems[res.Label] = res.Error
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"queries": queries, "jobs_found": found, "new_jobs": added, "problems": problems}})
}
