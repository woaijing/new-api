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

	channels := self.Group("/channels")
	channels.GET("", append(middleware.SupplierAuth(false), controller.ListSupplierChannels)...)
	channels.GET("/:id", append(middleware.SupplierAuth(false), controller.GetSupplierChannel)...)
	channels.GET("/:id/models", append(middleware.SupplierAuth(false), controller.FetchSupplierChannelModels)...)
	channels.POST("", append(middleware.SupplierAuth(true), controller.LimitSupplierChannelWrites, controller.SaveSupplierChannel)...)
	channels.PUT("/:id", append(middleware.SupplierAuth(true), controller.LimitSupplierChannelWrites, controller.SaveSupplierChannel)...)
	channels.DELETE("/:id", append(middleware.SupplierAuth(true), controller.LimitSupplierChannelWrites, controller.DeleteSupplierChannel)...)
	channels.POST("/:id/enable", append(middleware.SupplierAuth(true), controller.LimitSupplierChannelWrites, controller.SetSupplierChannelStatus)...)
	channels.POST("/:id/disable", append(middleware.SupplierAuth(true), controller.LimitSupplierChannelWrites, controller.SetSupplierChannelStatus)...)
	channels.POST("/:id/test", append(middleware.SupplierAuth(true), controller.LimitSupplierChannelWrites, controller.TestSupplierChannel)...)

	admin := api.Group("/admin/suppliers", middleware.DisableCache(), middleware.AdminAuth())
	handlePermissionRoute(admin, http.MethodGet, "", authz.SupplierRead, controller.ListSuppliers)
	handlePermissionRoute(admin, http.MethodGet, "/:id", authz.SupplierRead, controller.GetSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/approve", authz.SupplierWrite, controller.ApproveSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/reject", authz.SupplierWrite, controller.RejectSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/suspend", authz.SupplierWrite, controller.SuspendSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/resume", authz.SupplierWrite, controller.ResumeSupplier)
	handlePermissionRoute(admin, http.MethodPut, "/:id", authz.SupplierWrite, controller.PutSupplier)
}
