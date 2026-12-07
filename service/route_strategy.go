package service

import (
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/supplierstats"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/gin-gonic/gin"
)

type routeStrategyOptions struct {
	minSamples  int64
	minSuccess  float64
	tieRatio    float64
	priceWeight float64
	speedWeight float64
}

var requestRouteOptions = routeStrategyOptions{
	minSamples:  routeMinSamples(),
	minSuccess:  routeOption("ROUTE_MIN_SUCCESS_RATE", 0.9),
	tieRatio:    routeOption("ROUTE_TIE_RATIO", 0.1),
	priceWeight: routeOption("ROUTE_PRICE_WEIGHT", 0.5),
	speedWeight: routeOption("ROUTE_SPEED_WEIGHT", 0.5),
}

func routeMinSamples() int64 {
	samples, err := strconv.ParseInt(os.Getenv("ROUTE_MIN_SAMPLES"), 10, 64)
	if err != nil || samples < 1 {
		return 20
	}
	return samples
}

func routeOption(name string, fallback float64) float64 {
	value, err := strconv.ParseFloat(os.Getenv(name), 64)
	if err != nil || math.IsNaN(value) || value < 0 || value > 1 {
		return fallback
	}
	return value
}

type routeScore struct {
	group string
	price float64
	speed float64
	score float64
}

func orderSupplierGroups(strategy, modelName, userGroup string, groups []string,
	ratio func(userGroup, group, modelName string) float64,
	stats func(modelName, group string) (supplierstats.Stats, bool),
	options routeStrategyOptions, shuffle func(int, func(int, int)),
) ([]string, string) {
	if len(groups) < 2 {
		return slices.Clone(groups), "single_candidate"
	}
	if strategy != "price" && strategy != "speed" && strategy != "balanced" {
		return slices.Clone(groups), "default_order"
	}

	billingModelName := ResolveBillingModelName(modelName)
	scores := make([]routeScore, len(groups))
	minPrice, minSpeed, maxSpeed := math.Inf(1), math.Inf(1), 0.0
	for i, group := range groups {
		entry := &scores[i]
		entry.group = group
		entry.price = ratio(userGroup, group, billingModelName)
		// A free supplier keeps a zero price term. Normalize paid suppliers
		// against the cheapest positive price to avoid division by zero.
		if entry.price > 0 {
			minPrice = min(minPrice, entry.price)
		}
		if strategy == "price" {
			continue
		}
		metric, ok := stats(modelName, group)
		if !ok || metric.RequestCount < options.minSamples || !(metric.SuccessRate >= options.minSuccess) {
			continue
		}
		speed := metric.AvgTtftMs
		if speed <= 0 {
			speed = metric.AvgLatencyMs
		}
		if speed > 0 {
			entry.speed = float64(speed)
			minSpeed = min(minSpeed, entry.speed)
			maxSpeed = max(maxSpeed, entry.speed)
		}
	}

	priceWeight, speedWeight := options.priceWeight, options.speedWeight
	if priceWeight == 0 && speedWeight == 0 {
		priceWeight, speedWeight = 0.5, 0.5
	}
	for i := range scores {
		entry := &scores[i]
		entry.score = entry.price
		if strategy == "speed" && entry.speed > 0 {
			entry.score = entry.speed
		}
		if strategy == "balanced" {
			entry.score = priceWeight * (entry.price / minPrice)
			if maxSpeed > 0 {
				speed := entry.speed
				if speed == 0 {
					speed = maxSpeed
				}
				entry.score += speedWeight * (speed / minSpeed)
			}
		}
	}
	sort.SliceStable(scores, func(i, j int) bool {
		a, b := scores[i], scores[j]
		if strategy == "speed" && (a.speed > 0) != (b.speed > 0) {
			return a.speed > 0
		}
		return a.score < b.score
	})
	if strategy == "balanced" || (strategy == "speed" && scores[0].speed > 0) {
		limit := scores[0].score * (1 + options.tieRatio)
		end := 1
		for end < len(scores) && scores[end].score <= limit &&
			(strategy != "speed" || scores[end].speed > 0) {
			end++
		}
		if end > 1 {
			shuffle(end, func(i, j int) { scores[i], scores[j] = scores[j], scores[i] })
		}
	}

	ordered := make([]string, len(scores))
	for i, entry := range scores {
		ordered[i] = entry.group
	}
	if strategy != "price" && maxSpeed == 0 {
		return ordered, "insufficient_metrics"
	}
	return ordered, ""
}

func orderRequestSupplierGroups(strategy, modelName, userGroup string, groups []string) []string {
	ordered, _ := orderSupplierGroups(strategy, modelName, userGroup, groups,
		supplierRouteRatio, supplierstats.Get, requestRouteOptions, rand.Shuffle)
	return ordered
}

func supplierRouteRatio(userGroup, group, modelName string) float64 {
	return ResolveGroupRatio(userGroup, group, modelName).GroupRatio
}

// PreferredSupplierGroups previews the inherited Auto list without shuffling ties.
// As in relay selection, rank the Auto groups before looking for one serving the model.
func PreferredSupplierGroups(c *gin.Context, modelName string, enabledGroups []string,
	stats func(string, string) (supplierstats.Stats, bool),
) (map[string]string, map[string]string) {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	groups := slices.DeleteFunc(GetRequestAutoGroups(c, userGroup), func(group string) bool {
		return supplierDisabled(c, modelName, group)
	})
	preferred, basis := make(map[string]string), make(map[string]string)
	if len(groups) == 0 {
		return preferred, basis
	}
	serving := make(map[string]bool, len(enabledGroups))
	for _, group := range enabledGroups {
		serving[group] = true
	}
	for _, group := range model.GetCachedModelEnableGroups(ratio_setting.RoutingMatchModelName(modelName)) {
		serving[group] = true
	}
	candidates := 0
	for _, group := range groups {
		if serving[group] {
			candidates++
		}
	}
	for _, strategy := range []string{"price", "speed", "balanced"} {
		order, reason := orderSupplierGroups(strategy, modelName, userGroup, groups,
			supplierRouteRatio, stats, requestRouteOptions, func(int, func(int, int)) {})
		for _, group := range order {
			if !serving[group] {
				continue
			}
			if !supplier_setting.GetProfile(group).Hidden {
				preferred[strategy] = group
				if candidates == 1 {
					reason = "single_candidate"
				}
				if reason != "" {
					basis[strategy] = reason
				}
			}
			break
		}
	}
	return preferred, basis
}
