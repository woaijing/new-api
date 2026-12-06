package service

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func setupSubscriptionSettleTables(t *testing.T) {
	t.Helper()
	truncate(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM subscription_pre_consume_records")
		model.DB.Exec("DELETE FROM subscription_plans")
		_ = model.PurgeSubscriptionPlanCache()
	})
}

func seedSubscriptionPlanAndInstance(t *testing.T, userID int, total int64, used int64, allowWalletOverflow bool, endOffset time.Duration) *model.UserSubscription {
	t.Helper()
	plan := &model.SubscriptionPlan{
		Title:               fmt.Sprintf("Plan-%d", total),
		DurationUnit:        model.SubscriptionDurationDay,
		DurationValue:       1,
		TotalAmount:         total,
		QuotaResetPeriod:    model.SubscriptionResetNever,
		AllowWalletOverflow: common.GetPointer(allowWalletOverflow),
		Enabled:             true,
	}
	require.NoError(t, model.DB.Create(plan).Error)

	now := model.GetDBTimestamp()
	sub := &model.UserSubscription{
		UserId:              userID,
		PlanId:              plan.Id,
		AmountTotal:         total,
		AmountUsed:          used,
		StartTime:           now,
		EndTime:             now + int64(endOffset.Seconds()),
		Status:              "active",
		AllowWalletOverflow: allowWalletOverflow,
	}
	require.NoError(t, model.DB.Create(sub).Error)
	return sub
}

func newBillingTestContext(t *testing.T) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return c
}

func TestSettleUserSubscriptionDelta(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const userID = 901
	seedUser(t, userID, 0)

	t.Run("finite plan caps overrun and floors refund", func(t *testing.T) {
		sub := seedSubscriptionPlanAndInstance(t, userID, 100, 0, false, time.Hour)

		steps := []struct {
			name        string
			delta       int64
			wantApplied int64
			wantUsed    int64
		}{
			{name: "normal charge", delta: 40, wantApplied: 40, wantUsed: 40},
			{name: "overrun capped at total", delta: 75, wantApplied: 60, wantUsed: 100},
			{name: "full plan avoids int64 overflow", delta: math.MaxInt64, wantApplied: 0, wantUsed: 100},
			{name: "refund clamped at zero", delta: -500, wantApplied: -100, wantUsed: 0},
			{name: "zero delta is no-op", delta: 0, wantApplied: 0, wantUsed: 0},
		}

		for _, tc := range steps {
			applied, err := model.SettleUserSubscriptionDelta(sub.Id, tc.delta)
			require.NoError(t, err, tc.name)
			assert.Equal(t, tc.wantApplied, applied, tc.name)
			assert.Equal(t, tc.wantUsed, getSubscriptionUsed(t, sub.Id), tc.name)
		}
	})

	t.Run("unlimited plan saturates at MaxInt64 without overflow", func(t *testing.T) {
		sub := seedSubscriptionPlanAndInstance(t, userID, 0, math.MaxInt64-10, false, time.Hour)

		applied, err := model.SettleUserSubscriptionDelta(sub.Id, 100)
		require.NoError(t, err)
		assert.Equal(t, int64(10), applied)
		assert.Equal(t, int64(math.MaxInt64), getSubscriptionUsed(t, sub.Id))

		applied, err = model.SettleUserSubscriptionDelta(sub.Id, 1)
		require.NoError(t, err)
		assert.Zero(t, applied)
		assert.Equal(t, int64(math.MaxInt64), getSubscriptionUsed(t, sub.Id))
	})

	t.Run("invalid subscription id returns error", func(t *testing.T) {
		for _, id := range []int{0, -1} {
			applied, err := model.SettleUserSubscriptionDelta(id, 10)
			require.Error(t, err)
			assert.Zero(t, applied)
		}
	})
}

func TestBillingSessionSubscriptionSettleOverrunSwitchesPlanAndRejects(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const (
		userID            = 902
		tokenID           = 902
		tokenInitialQuota = 40_000_000
		planTotal         = int64(15_000_000)
		preConsume        = 5_000
		actualQuota       = 2_250_375
		fullDelta         = int64(actualQuota - preConsume)
		requestsPerPlan   = 7
		lastAppliedDelta  = planTotal - int64(requestsPerPlan-1)*int64(actualQuota) - int64(preConsume)
	)

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-overrun-switch", tokenInitialQuota)
	subA := seedSubscriptionPlanAndInstance(t, userID, planTotal, 0, false, time.Hour)
	subB := seedSubscriptionPlanAndInstance(t, userID, planTotal, 0, false, 2*time.Hour)

	runRequest := func(seq int) (*relaycommon.RelayInfo, *types.NewAPIError) {
		c := newBillingTestContext(t)
		info := &relaycommon.RelayInfo{
			RequestId:       fmt.Sprintf("req-sub-overrun-%d", seq),
			UserId:          userID,
			TokenId:         tokenID,
			TokenKey:        "sk-sub-overrun-switch",
			OriginModelName: "test-model",
			UserSetting: dto.UserSetting{
				BillingPreference:   "subscription_first",
				QuotaWarningEnabled: common.GetPointer(false),
			},
		}
		if apiErr := PreConsumeBilling(c, preConsume, info); apiErr != nil {
			return info, apiErr
		}
		require.NoError(t, SettleBilling(c, info, actualQuota))
		return info, nil
	}

	// Requests 1..7 exhaust subscription A; request 7 caps at planTotal.
	for i := range requestsPerPlan {
		info, apiErr := runRequest(i + 1)
		require.Nil(t, apiErr, "request %d should succeed on sub A", i+1)
		assert.Equal(t, subA.Id, info.SubscriptionId)
		if i < requestsPerPlan-1 {
			assert.Equal(t, fullDelta, info.SubscriptionPostDelta)
		} else {
			assert.Equal(t, lastAppliedDelta, info.SubscriptionPostDelta)
			require.NoError(t, info.Billing.Settle(actualQuota), "repeated settle must be idempotent")
			assert.Equal(t, lastAppliedDelta, info.SubscriptionPostDelta)

			other := model.NewLogOther()
			appendBillingInfo(info, other)
			snap := other.Snapshot()
			assert.Equal(t, int64(preConsume)+lastAppliedDelta, snap["subscription_consumed"])
			assert.Equal(t, int64(0), snap["subscription_remain"])
			assert.Equal(t, planTotal, snap["subscription_used"])
		}
	}
	assert.Equal(t, planTotal, getSubscriptionUsed(t, subA.Id))
	assert.Zero(t, getSubscriptionUsed(t, subB.Id))

	// Requests 8..14 automatically switch to subscription B and exhaust it.
	for i := range requestsPerPlan {
		info, apiErr := runRequest(requestsPerPlan + i + 1)
		require.Nil(t, apiErr, "request %d should succeed on sub B", requestsPerPlan+i+1)
		assert.Equal(t, subB.Id, info.SubscriptionId)
		if i == requestsPerPlan-1 {
			assert.Equal(t, lastAppliedDelta, info.SubscriptionPostDelta)
		}
	}
	assert.Equal(t, planTotal, getSubscriptionUsed(t, subB.Id))

	// Request 15 is rejected at pre-consume because both plans are full and wallet overflow is disabled.
	_, apiErr := runRequest(2*requestsPerPlan + 1)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())

	// Token quota still accounts for the full actual cost of all 14 completed requests.
	assert.Equal(t, tokenInitialQuota-2*requestsPerPlan*actualQuota, getTokenRemainQuota(t, tokenID))
}

func TestPostConsumeQuotaRejectsSubscriptionOverrun(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const (
		userID      = 903
		tokenID     = 903
		tokenRemain = 10_000
	)
	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-strict-post", tokenRemain)
	sub := seedSubscriptionPlanAndInstance(t, userID, 100, 90, false, time.Hour)

	info := &relaycommon.RelayInfo{
		UserId:         userID,
		TokenId:        tokenID,
		TokenKey:       "sk-sub-strict-post",
		BillingSource:  BillingSourceSubscription,
		SubscriptionId: sub.Id,
	}

	// PostConsumeQuota backs Realtime PreWssConsumeQuota and must stay strict.
	err := PostConsumeQuota(info, 25, 0, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "subscription used exceeds total")
	assert.Equal(t, int64(90), getSubscriptionUsed(t, sub.Id))
	assert.Zero(t, info.SubscriptionPostDelta)
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
}

func TestRecalculateTaskQuota_SubscriptionOverrunCapsPlan(t *testing.T) {
	setupSubscriptionSettleTables(t)
	ctx := context.Background()

	const (
		userID      = 904
		tokenID     = 904
		channelID   = 904
		preConsumed = 50
		actualQuota = 200
		tokenRemain = 500
	)

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-task-overrun", tokenRemain)
	seedChannel(t, channelID)
	sub := seedSubscriptionPlanAndInstance(t, userID, 1000, 950, false, time.Hour)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceSubscription, sub.Id)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("subscription overrun settle"))

	assert.Equal(t, int64(1000), getSubscriptionUsed(t, sub.Id))
	assert.Equal(t, actualQuota, task.Quota)
	assert.Equal(t, actualQuota, getTaskQuota(t, task.ID))
	assert.Equal(t, tokenRemain-(actualQuota-preConsumed), getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeConsume, log.Type)
	assert.Equal(t, actualQuota-preConsumed, log.Quota)
}

func TestBillingSessionSubscriptionCache(t *testing.T) {
	if dsn := os.Getenv("TEST_POSTGRES_DSN"); dsn != "" {
		db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
		var version string
		require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
		t.Logf("PostgreSQL %s", version)
		oldDB, oldLogDB := model.DB, model.LOG_DB
		model.DB, model.LOG_DB = db, db
		common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
		t.Cleanup(func() {
			model.DB, model.LOG_DB = oldDB, oldLogDB
			common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
		})
	}
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{}, &model.TopUp{},
		&model.SubscriptionPlan{}, &model.SubscriptionOrder{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
	require.False(t, common.RedisEnabled)
	require.False(t, common.BatchUpdateEnabled)

	const initialQuota = 1000
	user := model.User{Username: fmt.Sprintf("t06-cache-%d", time.Now().UnixNano()), Quota: initialQuota, Status: common.UserStatusEnabled}
	user.AffCode = user.Username
	require.NoError(t, db.Create(&user).Error)
	plan := model.SubscriptionPlan{
		Title: "T06 cache plan", DurationUnit: model.SubscriptionDurationDay, DurationValue: 1,
		Enabled: true, TotalAmount: 100, QuotaResetPeriod: model.SubscriptionResetNever,
	}
	require.NoError(t, db.Create(&plan).Error)
	t.Cleanup(func() {
		for _, row := range []any{&model.SubscriptionOrder{}, &model.TopUp{}, &model.UserSubscription{}, &model.Log{}, &model.Token{}} {
			assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(row).Error)
		}
		assert.NoError(t, db.Delete(&plan).Error)
		assert.NoError(t, db.Unscoped().Delete(&user).Error)
		assert.NoError(t, model.PurgeSubscriptionPlanCache())
	})

	var queries atomic.Int64
	const callback = "test:t06_subscription_queries"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "user_subscriptions" {
			queries.Add(1)
		}
	}))
	t.Cleanup(func() { assert.NoError(t, db.Callback().Query().Remove(callback)) })

	check := func(t *testing.T, want bool) {
		t.Helper()
		got, err := model.HasActiveUserSubscriptionCached(user.Id)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	t.Run("100 wallet sessions", func(t *testing.T) {
		c := newBillingTestContext(t)
		queries.Store(0)
		for i := range 100 {
			info := &relaycommon.RelayInfo{UserId: user.Id}
			_, apiErr := NewBillingSession(c, info, 0)
			require.Nil(t, apiErr, "session %d", i+1)
			require.Equal(t, BillingSourceWallet, info.BillingSource)
			require.Equal(t, int64(1), queries.Load(), "session %d", i+1)
		}
		t.Logf("100 sessions, %d subscription SQL query in total", queries.Load())
	})

	t.Run("post-commit invalidation", func(t *testing.T) {
		for _, create := range []struct {
			name string
			run  func(*testing.T)
		}{
			{"external order", func(t *testing.T) {
				order := model.SubscriptionOrder{
					UserId: user.Id, PlanId: plan.Id, TradeNo: user.Username,
					PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe, Status: common.TopUpStatusPending,
				}
				require.NoError(t, order.Insert())
				require.NoError(t, model.CompleteSubscriptionOrder(order.TradeNo, "", order.PaymentProvider, ""))
			}},
			{"wallet redemption", func(t *testing.T) {
				require.NoError(t, model.PurchaseSubscriptionWithBalance(user.Id, plan.Id))
			}},
			{"admin grant", func(t *testing.T) {
				_, err := model.AdminBindSubscription(user.Id, plan.Id, "")
				require.NoError(t, err)
			}},
		} {
			t.Run(create.name, func(t *testing.T) {
				check(t, false)
				create.run(t)
				check(t, true)
				var sub model.UserSubscription
				require.NoError(t, db.Where("user_id = ? AND status = ?", user.Id, "active").First(&sub).Error)
				switch create.name {
				case "external order":
					_, err := model.AdminInvalidateUserSubscription(sub.Id)
					require.NoError(t, err)
				case "wallet redemption":
					require.NoError(t, db.Model(&sub).Update("end_time", common.GetTimestamp()-10).Error)
					check(t, true)
					expired, err := model.ExpireDueSubscriptions(100)
					require.NoError(t, err)
					require.Positive(t, expired)
				case "admin grant":
					_, err := model.AdminDeleteUserSubscription(sub.Id)
					require.NoError(t, err)
				}
				check(t, false)
			})
		}
	})

	t.Run("200 concurrent cold checks", func(t *testing.T) {
		// Use a fresh user ID so all checks start with a cache miss.
		coldUser := model.User{Username: user.Username + "-cold", AffCode: "c" + user.AffCode}
		require.NoError(t, db.Create(&coldUser).Error)
		t.Cleanup(func() { assert.NoError(t, db.Unscoped().Delete(&coldUser).Error) })
		queries.Store(0)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 200 {
			wg.Go(func() {
				<-start
				hasSub, err := model.HasActiveUserSubscriptionCached(coldUser.Id)
				assert.NoError(t, err)
				assert.False(t, hasSub)
			})
		}
		close(start)
		wg.Wait()
		require.Equal(t, int64(1), queries.Load())
		t.Logf("200 concurrent checks, %d subscription SQL query", queries.Load())
	})

	t.Run("stale positive falls back to wallet", func(t *testing.T) {
		_, err := model.AdminBindSubscription(user.Id, plan.Id, "")
		require.NoError(t, err)
		check(t, true)
		var sub model.UserSubscription
		require.NoError(t, db.Where("user_id = ? AND status = ?", user.Id, "active").First(&sub).Error)
		require.NoError(t, db.Model(&sub).Update("end_time", common.GetTimestamp()-10).Error)
		check(t, true)

		token := model.Token{UserId: user.Id, Key: user.Username, Status: common.TokenStatusEnabled, RemainQuota: initialQuota}
		require.NoError(t, db.Create(&token).Error)
		c := newBillingTestContext(t)
		info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, RequestId: user.Username}
		session, apiErr := NewBillingSession(c, info, 11)
		require.Nil(t, apiErr)
		require.Equal(t, BillingSourceWallet, info.BillingSource)
		require.NoError(t, session.Settle(17))
		quota, err := model.GetUserQuota(user.Id, true)
		require.NoError(t, err)
		assert.Equal(t, initialQuota-17, quota)
		assert.Equal(t, initialQuota-17, getTokenRemainQuota(t, token.Id))
		assert.Zero(t, getSubscriptionUsed(t, sub.Id))
		_, err = model.AdminDeleteUserSubscription(sub.Id)
		require.NoError(t, err)
		t.Logf("wallet and token charged %d each, subscription charged 0", initialQuota-quota)
	})

	t.Run("positive cache expires with subscription", func(t *testing.T) {
		previousSyncFrequency := common.SyncFrequency
		common.SyncFrequency = 60
		t.Cleanup(func() { common.SyncFrequency = previousSyncFrequency })

		_, err := model.AdminBindSubscription(user.Id, plan.Id, "")
		require.NoError(t, err)
		var sub model.UserSubscription
		require.NoError(t, db.Where("user_id = ? AND status = ?", user.Id, "active").First(&sub).Error)
		expiry := time.Unix(time.Now().Unix()+4, 0)
		require.NoError(t, db.Model(&sub).Update("end_time", expiry.Unix()).Error)
		queries.Store(0)
		check(t, true)
		check(t, true)
		require.Equal(t, int64(1), queries.Load())

		// Cross the stored deadline without calling a writer that invalidates the cache.
		<-time.After(time.Until(expiry))
		check(t, false)
		require.Equal(t, int64(2), queries.Load())
	})
}
