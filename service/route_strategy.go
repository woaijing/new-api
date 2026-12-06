package service

import (
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
	"strconv"

	"github.com/QuantumNous/new-api/service/supplierstats"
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
) []string {
	if len(groups) < 2 || (strategy != "price" && strategy != "speed" && strategy != "balanced") {
		return slices.Clone(groups)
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
	return ordered
}

func orderRequestSupplierGroups(strategy, modelName, userGroup string, groups []string) []string {
	return orderSupplierGroups(strategy, modelName, userGroup, groups,
		func(userGroup, group, modelName string) float64 {
			return ResolveGroupRatio(userGroup, group, modelName).GroupRatio
		}, supplierstats.Get, requestRouteOptions, rand.Shuffle)
}
