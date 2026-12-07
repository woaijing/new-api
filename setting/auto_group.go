package setting

import (
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
)

const DefaultMaxTokenAutoGroups = 5

var autoGroups atomic.Pointer[[]string]

var DefaultUseAutoGroup = false

var maxTokenAutoGroups atomic.Int64

func init() {
	maxTokenAutoGroups.Store(DefaultMaxTokenAutoGroups)
	defaults := []string{"default"}
	autoGroups.Store(&defaults)
}

func ContainsAutoGroup(group string) bool {
	return slices.Contains(GetAutoGroups(), group)
}

func UpdateAutoGroupsByJsonString(jsonString string) error {
	groups := make([]string, 0)
	if err := common.Unmarshal([]byte(jsonString), &groups); err != nil {
		return err
	}
	autoGroups.Store(&groups)
	return nil
}

func AutoGroups2JsonString() string {
	jsonBytes, err := common.Marshal(GetAutoGroups())
	if err != nil {
		return "[]"
	}
	return string(jsonBytes)
}

// GetAutoGroups returns the current immutable snapshot. Callers must not modify it.
func GetAutoGroups() []string {
	return *autoGroups.Load()
}

func GetMaxTokenAutoGroups() int {
	return int(maxTokenAutoGroups.Load())
}

func ValidateMaxTokenAutoGroups(value string) error {
	maxCount, err := strconv.Atoi(value)
	if err != nil || maxCount <= 0 {
		return fmt.Errorf("MaxTokenAutoGroups must be a positive integer")
	}
	return nil
}

func UpdateMaxTokenAutoGroups(value string) error {
	if err := ValidateMaxTokenAutoGroups(value); err != nil {
		return err
	}
	maxCount, _ := strconv.Atoi(value)
	maxTokenAutoGroups.Store(int64(maxCount))
	return nil
}
