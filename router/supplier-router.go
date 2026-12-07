package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerSupplierRoutes(api *gin.RouterGroup) {
	self := api.Group("/supplier", middleware.DisableCache())
	self.POST("/apply", middleware.UserAuth(), controller.ApplySupplier)
	self.GET("/application", middleware.UserAuth(), controller.GetSupplierApplication)
	self.GET("/self", append(middleware.SupplierAuth(false), controller.GetSupplierSelf)...)
	self.PUT("/profile", append(middleware.SupplierAuth(true), controller.PutSupplierProfile)...)
	self.GET("/logs", append(middleware.SupplierAuth(false), controller.GetSupplierLogs)...)
	self.GET("/stats", append(middleware.SupplierAuth(false), controller.GetSupplierStats)...)

	self.GET("/pricing", append(middleware.SupplierAuth(false), controller.GetSupplierPricing)...)
	self.PUT("/pricing", append(middleware.SupplierAuth(true), controller.PutSupplierPricing)...)
	self.GET("/pricing/history", append(middleware.SupplierAuth(false), controller.ListSupplierPriceChanges)...)

	admin := api.Group("/admin/suppliers", middleware.DisableCache(), middleware.AdminAuth())
	handlePermissionRoute(admin, http.MethodGet, "", authz.SupplierRead, controller.ListSuppliers)
	handlePermissionRoute(admin, http.MethodGet, "/:id", authz.SupplierRead, controller.GetSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/approve", authz.SupplierWrite, controller.ApproveSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/reject", authz.SupplierWrite, controller.RejectSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/suspend", authz.SupplierWrite, controller.SuspendSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/resume", authz.SupplierWrite, controller.ResumeSupplier)
	handlePermissionRoute(admin, http.MethodPut, "/:id", authz.SupplierWrite, controller.PutSupplier)
	handlePermissionRoute(admin, http.MethodGet, "/pricing/history", authz.SupplierRead, controller.ListAdminSupplierPriceChanges)
}
