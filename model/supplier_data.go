package model

import (
	"context"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/samber/hot"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SupplierLogOther struct {
	CacheTokens         int64 `json:"cache_tokens,omitempty"`
	CacheCreationTokens int64 `json:"cache_creation_tokens,omitempty"`
}

type SupplierRequestLog struct {
	CreatedAt        int64            `json:"created_at"`
	RequestID        string           `json:"request_id"`
	UserID           int              `json:"user_id"`
	ModelName        string           `json:"model_name"`
	PromptTokens     int              `json:"prompt_tokens"`
	CompletionTokens int              `json:"completion_tokens"`
	Quota            int              `json:"quota"`
	UseTime          int              `json:"use_time"`
	IsStream         bool             `json:"is_stream"`
	Type             int              `json:"type"`
	ChannelID        int              `json:"channel_id"`
	ChannelName      string           `json:"channel_name"`
	Other            SupplierLogOther `json:"other" gorm:"-"`
}

type SupplierLogFilter struct {
	Start, End     int64
	ModelName      string
	ChannelID      int
	UserID         int
	RequestID      string
	IncludeRefunds bool
}

type supplierLogChannel struct {
	ID   int
	Name string
}

// supplierLogScope resolves owned channels in the primary database before
// querying LOG_DB. Replace the exclusive group check with supplier_id in T28.
func supplierLogScope(ctx context.Context, group string, start, end int64, channelID int) (*gorm.DB, []supplierLogChannel, error) {
	if group == "" {
		return nil, nil, ErrSupplierForbidden
	}
	var channels []supplierLogChannel
	owned := DB.WithContext(ctx).Model(&Channel{}).Select("id", "name").
		Where(clause.Eq{Column: clause.Column{Name: "group"}, Value: group})
	if channelID != 0 {
		owned = owned.Where("id = ?", channelID)
	}
	if err := owned.Order("id").Find(&channels).Error; err != nil {
		return nil, nil, err
	}
	if len(channels) == 0 {
		return nil, nil, nil
	}
	ids := make([]int, 0, len(channels))
	for _, channel := range channels {
		ids = append(ids, channel.ID)
	}
	query := LOG_DB.WithContext(ctx).Model(&Log{}).
		Where(clause.Eq{Column: clause.Column{Name: "group"}, Value: group}).
		Where("created_at >= ? AND created_at < ? AND channel_id IN ?", start, end, ids)
	return query, channels, nil
}

func GetSupplierRequestLogs(ctx context.Context, group string, filter SupplierLogFilter, offset, limit int) ([]SupplierRequestLog, int64, error) {
	items := make([]SupplierRequestLog, 0)
	query, channels, err := supplierLogScope(ctx, group, filter.Start, filter.End, filter.ChannelID)
	if err != nil || query == nil {
		return items, 0, err
	}
	types := []int{LogTypeConsume, LogTypeError}
	if filter.IncludeRefunds {
		types = append(types, LogTypeRefund)
	}
	query = query.Where("type IN ?", types)
	if filter.ModelName != "" {
		query = query.Where("model_name = ?", filter.ModelName)
	}
	if filter.UserID != 0 {
		query = query.Where("user_id = ?", filter.UserID)
	}
	if filter.RequestID != "" {
		query = query.Where("request_id = ?", filter.RequestID)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []struct {
		SupplierRequestLog `gorm:"embedded"`
		RawOther           string
	}
	order := "created_at DESC, id DESC"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("")
	}
	err = query.Select("created_at, request_id, user_id, model_name, prompt_tokens, completion_tokens, quota, use_time, is_stream, type, channel_id, other AS raw_other").
		Order(order).Offset(offset).Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	names := make(map[int]string, len(channels))
	for _, channel := range channels {
		names[channel.ID] = channel.Name
	}
	for _, row := range rows {
		item := row.SupplierRequestLog
		item.ChannelName = names[item.ChannelID]
		// Read only exact top-level public keys. Decode as a map first because
		// struct decoding also accepts case-insensitive field names.
		var other map[string]common.RawMessage
		if common.UnmarshalJsonStr(row.RawOther, &other) == nil {
			_ = common.Unmarshal(other["cache_tokens"], &item.Other.CacheTokens)
			_ = common.Unmarshal(other["cache_creation_tokens"], &item.Other.CacheCreationTokens)
		}
		items = append(items, item)
	}
	return items, total, nil
}

type SupplierUsageStat struct {
	Day              int64   `json:"day"`
	ModelName        string  `json:"model_name"`
	RequestCount     int64   `json:"request_count"`
	SuccessCount     int64   `json:"success_count"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Quota            int64   `json:"quota"`
	SuccessRate      float64 `json:"success_rate" gorm:"-"`
	AvgUseTime       float64 `json:"avg_use_time" gorm:"-"`
	Revenue          *int64  `json:"revenue" gorm:"-"`
}

var supplierUsageCache = hot.NewHotCache[string, []SupplierUsageStat](hot.LRU, 256).
	WithTTL(time.Minute).Build()

func GetSupplierUsageStats(ctx context.Context, supplierID int, group string, start, end int64) ([]SupplierUsageStat, error) {
	items := make([]SupplierUsageStat, 0)
	query, channels, err := supplierLogScope(ctx, group, start, end, 0)
	if err != nil || query == nil {
		return items, err
	}
	// Revalidate ownership on every read, including cache hits. A change to
	// the channel set invalidates the cached projection.
	ids := make([]int, 0, len(channels))
	for _, channel := range channels {
		ids = append(ids, channel.ID)
	}
	key := fmt.Sprintf("%d:%s:%d:%d:%v", supplierID, group, start, end, ids)
	if cached, found, _ := supplierUsageCache.Get(key); found {
		return cached, nil
	}

	var rows []struct {
		SupplierUsageStat `gorm:"embedded"`
		UseTimeSum        int64
	}
	err = query.Where("type IN ?", []int{LogTypeConsume, LogTypeError}).
		Select(`created_at - (created_at % 86400) AS day, model_name,
			COUNT(*) AS request_count, SUM(CASE WHEN type = ? THEN 1 ELSE 0 END) AS success_count,
			COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(completion_tokens), 0) AS completion_tokens,
			COALESCE(SUM(quota), 0) AS quota, COALESCE(SUM(use_time), 0) AS use_time_sum`, LogTypeConsume).
		Group("created_at - (created_at % 86400), model_name").Order("day, model_name").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		item := row.SupplierUsageStat
		item.SuccessRate = float64(row.SuccessCount) / float64(row.RequestCount)
		item.AvgUseTime = float64(row.UseTimeSum) / float64(row.RequestCount)
		items = append(items, item)
	}
	supplierUsageCache.Set(key, items)
	return items, nil
}
