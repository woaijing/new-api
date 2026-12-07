package middleware

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const supplierContextKey = "supplier_identity"

type SupplierIdentity struct {
	ID        int
	GroupName string
	Status    string
}

func CurrentSupplier(c *gin.Context) (SupplierIdentity, bool) {
	value, exists := c.Get(supplierContextKey)
	identity, ok := value.(SupplierIdentity)
	return identity, exists && ok
}

// SupplierAuth authenticates the account, then resolves its owned supplier.
func SupplierAuth(write bool) []gin.HandlerFunc {
	return []gin.HandlerFunc{UserAuth(), func(c *gin.Context) {
		supplier, err := model.FindSupplierByUser(c.GetInt("id"))
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil &&
			(supplier.GroupName == nil || supplier.Status != model.SupplierActive &&
				(write || supplier.Status != model.SupplierSuspended)) {
			abortWithWebMessage(c, http.StatusForbidden, "SUPPLIER_FORBIDDEN", common.NewMessage("Supplier access is forbidden"))
			return
		}
		if err != nil {
			abortWithWebMessage(c, http.StatusInternalServerError, "SUPPLIER_INTERNAL_ERROR", common.NewMessage("Database error, please contact the administrator"))
			return
		}
		c.Set(supplierContextKey, SupplierIdentity{ID: supplier.ID, GroupName: *supplier.GroupName, Status: supplier.Status})
		c.Next()
	}}
}
