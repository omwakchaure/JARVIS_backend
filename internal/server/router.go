package server

import (
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"

	"jarvis/backend/internal/handlers"
)

func New(h handlers.Handler, frontendOrigins []string) *gin.Engine {
	router := gin.New()
	router.Use(gin.Logger(), gin.Recovery())
	router.MaxMultipartMemory = 8 << 20
	router.Use(cors.New(cors.Config{
		AllowOrigins:  frontendOrigins,
		AllowMethods:  []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:  []string{"Origin", "Content-Type", "Accept", "Authorization"},
		ExposeHeaders: []string{"Content-Disposition"},
		MaxAge:        12 * time.Hour,
	}))

	api := router.Group("/api/v1")
	api.GET("/health", h.Health)
	api.GET("/stats", h.Stats)

	api.GET("/companies", h.ListCompanies)
	api.GET("/email-applications", h.ListEmailApplications)
	api.POST("/email-applications/import", h.ImportEmailApplications)
	api.PATCH("/email-applications/:id", h.UpdateEmailApplication)
	api.POST("/email-applications/:id/send", h.SendEmailApplication)
	api.POST("/email-applications/send-batch", h.SendEmailApplicationsBatch)
	api.POST("/companies", h.CreateCompany)
	api.PATCH("/companies/:id", h.UpdateCompany)
	api.DELETE("/companies/:id", h.DeleteCompany)
	api.POST("/companies/:id/scan", h.ScanCompany)

	api.POST("/scan", h.ScanAll)
	api.GET("/sources", h.Sources)
	api.POST("/search", h.Search)
	api.GET("/jsearch/daily", h.JSearchDailyMatches)
	api.POST("/jsearch/daily/refresh", h.RefreshDailyJobFeeds)
	api.GET("/searches", h.ListSavedSearches)
	api.POST("/searches", h.CreateSavedSearch)
	api.PATCH("/searches/:id", h.UpdateSavedSearch)
	api.DELETE("/searches/:id", h.DeleteSavedSearch)
	api.POST("/searches/:id/run", h.RunSavedSearch)
	api.GET("/scan-runs", h.ListScanRuns)

	api.GET("/jobs", h.ListJobs)
	api.POST("/jobs", h.CreateJob)
	api.GET("/jobs/:id", h.GetJob)
	api.PATCH("/jobs/:id", h.UpdateJob)
	api.DELETE("/jobs/:id", h.DeleteJob)

	api.GET("/applications", h.ListApplications)
	api.POST("/applications", h.CreateApplication)
	api.PATCH("/applications/:id", h.UpdateApplication)
	api.DELETE("/applications/:id", h.DeleteApplication)

	api.POST("/analyze", h.QuickAnalyze)
	api.GET("/resumes", h.ListResumes)
	api.POST("/resumes", h.UploadResume)
	api.GET("/resumes/:id", h.GetResume)
	api.PATCH("/resumes/:id", h.UpdateResume)
	api.DELETE("/resumes/:id", h.DeleteResume)
	api.GET("/resumes/:id/file", h.ResumeFile)
	api.POST("/resumes/:id/reanalyze", h.ReanalyzeResume)
	api.POST("/resumes/:id/match", h.MatchResume)
	api.GET("/resumes/:id/matches", h.ResumeJobMatches)
	api.POST("/resumes/:id/find-jobs", h.FindJobsForResume)
	api.POST("/resumes/:id/ai-review", h.AIReviewResume)
	api.POST("/resumes/:id/cover-letter", h.CoverLetter)
	return router
}
