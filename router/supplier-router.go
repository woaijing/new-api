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

	self.GET("/balance", append(middleware.SupplierAuth(false), controller.SupplierBalance)...)
	self.GET("/usage/daily", append(middleware.SupplierAuth(false), controller.SupplierDailyUsage)...)
	self.GET("/settlements", append(middleware.SupplierAuth(false), controller.ListSupplierSettlements(false))...)
	self.GET("/settlements/:id", append(middleware.SupplierAuth(false), controller.GetSupplierSettlement(false))...)
	self.GET("/withdrawals", append(middleware.SupplierAuth(false), controller.ListSupplierWithdrawals(false))...)
	self.POST("/withdrawals", append(middleware.SupplierAuth(false), controller.CreateSupplierWithdrawal)...)
	self.GET("/payout", append(middleware.SupplierAuth(false), controller.GetSupplierPayout(false))...)
	self.PUT("/payout", append(middleware.SupplierAuth(false), controller.PutSupplierPayout)...)

	admin := api.Group("/admin/suppliers", middleware.DisableCache(), middleware.AdminAuth())
	handlePermissionRoute(admin, http.MethodGet, "", authz.SupplierRead, controller.ListSuppliers)
	handlePermissionRoute(admin, http.MethodGet, "/:id", authz.SupplierRead, controller.GetSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/approve", authz.SupplierWrite, controller.ApproveSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/reject", authz.SupplierWrite, controller.RejectSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/suspend", authz.SupplierWrite, controller.SuspendSupplier)
	handlePermissionRoute(admin, http.MethodPost, "/:id/resume", authz.SupplierWrite, controller.ResumeSupplier)
	handlePermissionRoute(admin, http.MethodPut, "/:id", authz.SupplierWrite, controller.PutSupplier)
	handlePermissionRoute(admin, http.MethodGet, "/settlements", authz.SupplierRead, controller.ListSupplierSettlements(true))
	handlePermissionRoute(admin, http.MethodGet, "/settlements/:id", authz.SupplierRead, controller.GetSupplierSettlement(true))
	handlePermissionRoute(admin, http.MethodGet, "/withdrawals", authz.SupplierRead, controller.ListSupplierWithdrawals(true))
	handlePermissionRoute(admin, http.MethodGet, "/:id/payout", authz.SupplierRead, controller.GetSupplierPayout(true))
	handlePermissionRoute(admin, http.MethodPost, "/withdrawals/:id/paid", authz.SupplierWrite, controller.ReviewSupplierWithdrawal(true))
	handlePermissionRoute(admin, http.MethodPost, "/withdrawals/:id/reject", authz.SupplierWrite, controller.ReviewSupplierWithdrawal(false))
	handlePermissionRoute(admin, http.MethodPost, "/:id/adjustments", authz.SupplierWrite, controller.AdjustSupplierBalance)
	handlePermissionRoute(admin, http.MethodPost, "/usage/recalculate", authz.SupplierWrite, controller.RecalculateSupplierDay)
}
