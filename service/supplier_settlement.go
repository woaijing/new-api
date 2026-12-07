package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

func StartSupplierSettlementTask() {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			_, err := model.RunSupplierSettlement(ctx, time.Now())
			cancel()
			if err != nil {
				common.SysError("supplier settlement: " + err.Error())
			}
			<-ticker.C
		}
	}()
}
