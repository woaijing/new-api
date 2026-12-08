package perfmetrics

import (
	"context"
	"slices"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/samber/lo"
	"gorm.io/gorm/clause"
)

const (
	maxUptimeDays      = 30
	supplierUptimeDays = 7
)

type UptimePoint struct {
	Date         string   `json:"date"`
	SampleCount  int64    `json:"sample_count"`
	UptimeRate   *float64 `json:"uptime_rate,omitempty"`
	Insufficient bool     `json:"insufficient,omitempty"`
}

type UptimeResult struct {
	ModelName        string                   `json:"model_name"`
	Timezone         string                   `json:"timezone"`
	Overall          []UptimePoint            `json:"overall"`
	Groups           map[string][]UptimePoint `json:"groups"`
	GroupUptime7Days map[string]float64       `json:"group_uptime_7d"`
}

var uptimeCache = struct {
	sync.Mutex
	day  time.Time
	rows map[string][]model.PerfMetricDaily
}{}

func siteDay(now time.Time) time.Time {
	common.OptionMapRWMutex.RLock()
	zone := operation_setting.GetGeneralSetting().SiteTimezone
	common.OptionMapRWMutex.RUnlock()
	location, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" {
		location, _ = time.LoadLocation("Asia/Shanghai")
	}
	local := now.In(location)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
}

func sampleRatio(numerator, denominator int64) *float64 {
	if denominator <= 0 {
		return nil
	}
	rate := min(1, max(0, float64(numerator)/float64(denominator)))
	return &rate
}

// rollupCompletedDays checks for missing dates at startup and then processes
// yesterday. Leave time for other nodes to flush their last completed bucket.
func rollupCompletedDays(ctx context.Context, now, today time.Time, backfill bool, bucketSeconds int64, flushInterval time.Duration) (bool, error) {
	yesterday := today.AddDate(0, 0, -1)
	first := yesterday
	if backfill {
		first = today.AddDate(0, 0, -maxUptimeDays)
	}
	end := today
	nextBucket := today.Unix() + (bucketSeconds-today.Unix()%bucketSeconds)%bucketSeconds
	yesterdayReady := !now.Before(time.Unix(nextBucket, 0).Add(2 * flushInterval))
	if !yesterdayReady {
		end = yesterday
	}
	if !first.Before(end) {
		return false, nil
	}
	dates, err := model.CompletedPerfMetricDates(ctx, today.Location().String(), first.Format(time.DateOnly), end.Format(time.DateOnly))
	if err != nil {
		return false, err
	}
	complete := yesterdayReady
	for day := first; day.Before(end); day = day.AddDate(0, 0, 1) {
		if slices.Contains(dates, day.Format(time.DateOnly)) {
			continue
		}
		done, err := model.RollupPerfMetricDate(ctx, day)
		if err != nil {
			return false, err
		}
		complete = complete && done
	}
	return complete, nil
}

func queryDailyRows(ctx context.Context, name string, today time.Time) ([]model.PerfMetricDaily, error) {
	uptimeCache.Lock()
	if !sameSiteDay(uptimeCache.day, today) {
		uptimeCache.day = today
		uptimeCache.rows = make(map[string][]model.PerfMetricDaily)
	}
	rows, ok := uptimeCache.rows[name]
	uptimeCache.Unlock()
	if ok {
		return rows, nil
	}

	first := today.AddDate(0, 0, -maxUptimeDays)
	err := model.DB.WithContext(ctx).
		Where("model_name IN ? AND timezone = ? AND date >= ? AND date < ?",
			[]string{name, ""}, today.Location().String(), first.Format(time.DateOnly), today.Format(time.DateOnly)).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	completed := 0
	for _, row := range rows {
		if row.ModelName == "" {
			completed++
		}
	}
	if completed == maxUptimeDays {
		uptimeCache.Lock()
		if sameSiteDay(uptimeCache.day, today) && len(uptimeCache.rows) < 2000 {
			uptimeCache.rows[name] = rows
		}
		uptimeCache.Unlock()
	}
	return rows, nil
}

func sameSiteDay(a, b time.Time) bool {
	return a.Equal(b) && a.Location().String() == b.Location().String()
}

// QueryUptime returns the latest complete calendar dates, restricted to
// currently visible groups supplied by the caller.
func QueryUptime(ctx context.Context, name string, days int, groups []string) (UptimeResult, error) {
	today := siteDay(time.Now())
	days = min(maxUptimeDays, max(1, days))
	result := UptimeResult{
		ModelName:        name,
		Timezone:         today.Location().String(),
		Overall:          make([]UptimePoint, days),
		Groups:           make(map[string][]UptimePoint, len(groups)),
		GroupUptime7Days: make(map[string]float64, len(groups)),
	}
	minSamples := uptimeMinSamples()
	dateIndex := make(map[string]int, days)
	for i := range days {
		date := today.AddDate(0, 0, i-days).Format(time.DateOnly)
		dateIndex[date] = i
		result.Overall[i] = UptimePoint{Date: date, Insufficient: true}
	}
	for _, group := range groups {
		result.Groups[group] = slices.Clone(result.Overall)
	}
	if len(groups) == 0 {
		return result, nil
	}
	rows, err := queryDailyRows(ctx, name, today)
	if err != nil {
		return UptimeResult{}, err
	}
	successes := make([]int64, days)
	weekly := make(map[string]struct{ samples, successes int64 }, len(groups))
	weekStart := today.AddDate(0, 0, -supplierUptimeDays).Format(time.DateOnly)
	for _, row := range rows {
		points, visible := result.Groups[row.Group]
		if row.ModelName == "" || !visible {
			continue
		}
		if row.Date >= weekStart {
			total := weekly[row.Group]
			total.samples += row.SampleCount
			total.successes += row.SuccessCount
			weekly[row.Group] = total
		}
		i, inWindow := dateIndex[row.Date]
		if !inWindow {
			continue
		}
		points[i].SampleCount = row.SampleCount
		points[i].Insufficient = row.SampleCount < minSamples
		if !points[i].Insufficient {
			points[i].UptimeRate = sampleRatio(row.SuccessCount, row.SampleCount)
		}
		result.Overall[i].SampleCount += row.SampleCount
		successes[i] += row.SuccessCount
	}
	for group, total := range weekly {
		if rate := uptimeRate(total.successes, total.samples, minSamples); rate != nil {
			result.GroupUptime7Days[group] = *rate
		}
	}
	for i := range result.Overall {
		point := &result.Overall[i]
		point.Insufficient = point.SampleCount < minSamples
		if !point.Insufficient {
			point.UptimeRate = sampleRatio(successes[i], point.SampleCount)
		}
	}
	return result, nil
}

// SupplierUptime7Days returns sample-weighted uptime across the group's models.
// Callers must enforce supplier visibility before exposing the result.
func SupplierUptime7Days(ctx context.Context, group string) (*float64, error) {
	if group == "" {
		return nil, nil
	}
	rates, err := SupplierUptime7DaysAll(ctx, []string{group})
	return rates[group], err
}

func SupplierUptime7DaysAll(ctx context.Context, groups []string) (map[string]*float64, error) {
	rates := make(map[string]*float64, len(groups))
	if len(groups) == 0 {
		return rates, nil
	}
	today := siteDay(time.Now())
	var totals []model.PerfMetricDaily
	err := model.DB.WithContext(ctx).Model(&model.PerfMetricDaily{}).
		Select("?, SUM(success_count) AS success_count, SUM(sample_count) AS sample_count", clause.Column{Name: "group"}).
		Where(clause.IN{Column: clause.Column{Name: "group"}, Values: lo.ToAnySlice(groups)}).
		Where("timezone = ? AND date >= ? AND date < ?", today.Location().String(), today.AddDate(0, 0, -supplierUptimeDays).Format(time.DateOnly), today.Format(time.DateOnly)).
		Clauses(clause.GroupBy{Columns: []clause.Column{{Name: "group"}}}).
		Find(&totals).Error
	if err != nil {
		return nil, err
	}
	minSamples := uptimeMinSamples()
	for _, total := range totals {
		rates[total.Group] = uptimeRate(total.SuccessCount, total.SampleCount, minSamples)
	}
	return rates, nil
}

func uptimeRate(successes, samples, minSamples int64) *float64 {
	if samples < minSamples {
		return nil
	}
	return sampleRatio(successes, samples)
}
