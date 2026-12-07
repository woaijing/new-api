package model

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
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

// Resolve live and historical channels on DB, then apply the scope on LOG_DB.
func supplierLogScope(ctx context.Context, supplierID int, group string, start, end int64, channelID int) (*gorm.DB, []supplierLogChannel, []int, error) {
	if supplierID <= 0 || group == "" {
		return nil, nil, nil, ErrSupplierForbidden
	}
	db := DB.WithContext(ctx)
	var supplier Supplier
	if err := db.Select("reviewed_at").Where("id = ? AND group_name = ? AND status IN ?", supplierID, group, []string{SupplierActive, SupplierSuspended}).Take(&supplier).Error; err != nil {
		return nil, nil, nil, err
	}
	if supplier.ReviewedAt != nil {
		start = max(start, supplier.ReviewedAt.Unix())
	}
	query := LOG_DB.WithContext(ctx).Model(&Log{}).Where("created_at >= ? AND created_at < ?", start, end)
	if channelID != 0 {
		query = query.Where("channel_id = ?", channelID)
	}

	// Only group-matching logs can need fallback. Resolve their IDs in batches
	// alongside the known live and deleted channels that belong to the supplier.
	groupMatch := clause.Eq{Column: clause.Column{Name: "group"}, Value: group}
	var candidates []int
	if err := query.Session(&gorm.Session{}).Where(groupMatch).
		Where("type IN ?", []int{LogTypeConsume, LogTypeError, LogTypeRefund}).
		Distinct("COALESCE(channel_id, 0)").Pluck("COALESCE(channel_id, 0)", &candidates).Error; err != nil {
		return nil, nil, nil, err
	}
	owned := db.Model(&Channel{}).Select("id", "name").Where("supplier_id = ?", supplierID)
	history := db.Model(&SupplierChannelOwner{}).Where("supplier_id = ?", supplierID).
		Where("channel_id NOT IN (?)", db.Model(&Channel{}).Select("id"))
	if channelID != 0 {
		owned = owned.Where("id = ?", channelID)
		history = history.Where("channel_id = ?", channelID)
	}
	var channels []supplierLogChannel
	if err := owned.Find(&channels).Error; err != nil {
		return nil, nil, nil, err
	}
	var ids []int
	if err := history.Pluck("channel_id", &ids).Error; err != nil {
		return nil, nil, nil, err
	}
	for _, row := range channels {
		ids = append(ids, row.ID)
	}
	var fallback []int
	for batch := range slices.Chunk(candidates, 1000) {
		known, err := supplierChannelOwners(db, batch)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, id := range batch {
			if _, exists := known[id]; !exists {
				fallback = append(fallback, id)
			}
		}
	}
	if len(ids) == 0 && len(fallback) == 0 {
		return nil, nil, nil, nil
	}
	slices.Sort(ids)
	slices.Sort(fallback)
	var unknown clause.Expression = clause.Expr{SQL: "channel_id IN ?", Vars: []any{fallback}}
	if slices.Contains(fallback, 0) {
		unknown = clause.Or(unknown, clause.Eq{Column: "channel_id", Value: nil})
	}
	query = query.Where(clause.Or(
		clause.Expr{SQL: "channel_id IN ?", Vars: []any{ids}},
		clause.And(groupMatch, unknown),
	))
	// Use zero as a delimiter. Persisted channel IDs are positive.
	return query, channels, append(append(ids, 0), fallback...), nil
}

func GetSupplierRequestLogs(ctx context.Context, supplierID int, group string, filter SupplierLogFilter, offset, limit int) ([]SupplierRequestLog, int64, error) {
	items := make([]SupplierRequestLog, 0)
	query, channels, _, err := supplierLogScope(ctx, supplierID, group, filter.Start, filter.End, filter.ChannelID)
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
	query, _, ids, err := supplierLogScope(ctx, supplierID, group, start, end, 0)
	if err != nil {
		return nil, err
	}
	db := DB.WithContext(ctx)
	calendar, err := readSupplierCalendar(db)
	if err != nil {
		return nil, err
	}
	type dayWindow struct {
		date         string
		begins, ends int64
	}
	var windows []dayWindow
	first, last := time.Unix(start, 0).UTC(), time.Unix(end-1, 0).UTC()
	day := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -2)
	for limit := last.AddDate(0, 0, 2); !day.After(limit); day = day.AddDate(0, 0, 1) {
		begin, finish := calendar.start(day), calendar.start(day.AddDate(0, 0, 1))
		if finish > start && begin < end && finish > begin {
			windows = append(windows, dayWindow{day.Format(time.DateOnly), begin, finish})
		}
	}
	key := fmt.Sprintf("%d:%s:%d:%d:%v:%v", supplierID, group, start, end, ids, windows)
	if cached, found, _ := supplierUsageCache.Get(key); found {
		items = slices.Clone(cached)
	} else if query != nil && len(windows) != 0 {
		var bucket strings.Builder
		bucket.WriteString("CASE")
		args := make([]any, 0, len(windows)+1)
		for i, window := range windows {
			fmt.Fprintf(&bucket, " WHEN created_at < ? THEN %d", i)
			args = append(args, window.ends)
		}
		bucket.WriteString(" END")
		args = append(args, LogTypeConsume)

		var rows []struct {
			SupplierUsageStat `gorm:"embedded"`
			UseTimeSum        int64
		}
		err = query.Where("type IN ?", []int{LogTypeConsume, LogTypeError}).
			Select(bucket.String()+` AS day, model_name, COUNT(*) AS request_count,
				SUM(CASE WHEN type = ? THEN 1 ELSE 0 END) AS success_count,
				COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(completion_tokens), 0) AS completion_tokens,
				COALESCE(SUM(quota), 0) AS quota, COALESCE(SUM(use_time), 0) AS use_time_sum`, args...).
			Group("day, model_name").Find(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			item := row.SupplierUsageStat
			item.Day = windows[item.Day].begins
			item.SuccessRate = float64(row.SuccessCount) / float64(row.RequestCount)
			item.AvgUseTime = float64(row.UseTimeSum) / float64(row.RequestCount)
			items = append(items, item)
		}
		supplierUsageCache.Set(key, slices.Clone(items))
	}

	// Revenue is the complete daily settlement amount, even if the request
	// clips the log window. Read it fresh so a recalculation is visible at once.
	dates := make(map[string]int64, len(windows))
	labels := make([]string, 0, len(windows))
	for _, window := range windows {
		dates[window.date] = window.begins
		labels = append(labels, window.date)
	}
	var revenue []SupplierUsageDaily
	if err := db.Model(&SupplierUsageDaily{}).Where("supplier_id = ? AND day IN ?", supplierID, labels).
		Select("day, model_name, SUM(income_quota) AS income_quota").Group("day, model_name").Scan(&revenue).Error; err != nil {
		return nil, err
	}
	type statKey struct {
		day   int64
		model string
	}
	positions := make(map[statKey]int, len(items))
	for i, item := range items {
		positions[statKey{item.Day, item.ModelName}] = i
	}
	for _, row := range revenue {
		day := dates[row.Day]
		if i, ok := positions[statKey{day, row.ModelName}]; ok {
			items[i].Revenue = new(row.IncomeQuota)
		} else {
			items = append(items, SupplierUsageStat{Day: day, ModelName: row.ModelName, Revenue: new(row.IncomeQuota)})
		}
	}
	slices.SortFunc(items, func(a, b SupplierUsageStat) int {
		if a.Day != b.Day {
			return cmp.Compare(a.Day, b.Day)
		}
		return cmp.Compare(a.ModelName, b.ModelName)
	})
	return items, nil
}
