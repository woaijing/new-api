package supplier_setting

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
)

const ProfilesOption = "supplier_setting.profiles"

type Profile struct {
	DisplayName     string   `json:"display_name"`
	Description     string   `json:"description"`
	LongDescription string   `json:"long_description,omitempty"`
	Website         string   `json:"website,omitempty"`
	JoinedAt        *int64   `json:"joined_at,omitempty"`
	Icon            string   `json:"icon"`
	Tags            []string `json:"tags"`
	Sort            int      `json:"sort"`
	Hidden          bool     `json:"hidden"`
}

type profiles map[string]Profile

var current atomic.Pointer[profiles]

const PerfMetricsEnabledOption = "perf_metrics_setting.enabled"

// The low bit marks a disabled setting. The remaining bits identify its
// generation so re-enabling cannot expose a snapshot from before a disable.
var metricsState atomic.Uint64

func MetricsState() (generation uint64, enabled bool) {
	state := metricsState.Load()
	return state, state&1 == 0
}

// SetMetricsEnabled is called by serialized option updates.
func SetMetricsEnabled(enabled bool) {
	state, wasEnabled := MetricsState()
	if enabled != wasEnabled {
		metricsState.Store(state + 1)
	}
}

// profileOption exposes the atomic configuration to the existing config manager.
type profileOption struct{}

func (profileOption) MarshalJSON() ([]byte, error) {
	if saved := current.Load(); saved != nil {
		return common.Marshal(*saved)
	}
	return []byte("{}"), nil
}

func (*profileOption) UnmarshalJSON(data []byte) error {
	return LoadProfiles(string(data))
}

func init() {
	config.GlobalConfig.Register("supplier_setting", &struct {
		Profiles profileOption `json:"profiles"`
	}{})
}

func GetProfile(group string) Profile {
	saved := current.Load()
	if saved == nil {
		return Profile{}
	}
	profile, ok := (*saved)[group]
	if ok && profile.DisplayName == "" {
		profile.DisplayName = group
	}
	profile.Tags = slices.Clone(profile.Tags)
	if profile.JoinedAt != nil {
		profile.JoinedAt = new(*profile.JoinedAt)
	}
	return profile
}

func GetProfiles() map[string]Profile {
	saved := current.Load()
	result := make(map[string]Profile)
	if saved == nil {
		return result
	}
	for group, profile := range *saved {
		if profile.DisplayName == "" {
			profile.DisplayName = group
		}
		profile.Tags = slices.Clone(profile.Tags)
		if profile.JoinedAt != nil {
			profile.JoinedAt = new(*profile.JoinedAt)
		}
		result[group] = profile
	}
	return result
}

func ValidateProfiles(value string, groups map[string]string) error {
	_, err := parseProfiles(value, groups, false)
	return err
}

func LoadProfiles(value string) error {
	next, err := parseProfiles(value, setting.GetUserUsableGroupsCopy(), true)
	if err != nil {
		return err
	}
	current.Store(&next)
	return nil
}

func parseProfiles(value string, groups map[string]string, skipUnknownGroups bool) (profiles, error) {
	var next profiles
	if err := common.UnmarshalJsonStr(value, &next); err != nil {
		return nil, err
	}
	if next == nil {
		next = make(profiles)
	}
	var skippedGroups []string
	for group, profile := range next {
		if _, exists := groups[group]; !exists || group == "" {
			if !skipUnknownGroups {
				return nil, fmt.Errorf("unknown supplier group %q", group)
			}
			delete(next, group)
			skippedGroups = append(skippedGroups, group)
			continue
		}
		if utf8.RuneCountInString(profile.DisplayName) > 128 || utf8.RuneCountInString(profile.Description) > 1024 {
			return nil, fmt.Errorf("supplier profile text is too long for group %q", group)
		}
		if utf8.RuneCountInString(profile.LongDescription) > 4000 {
			return nil, fmt.Errorf("supplier long description is too long for group %q", group)
		}
		if profile.Website != "" {
			address, err := url.Parse(profile.Website)
			if err != nil || len(profile.Website) > 512 || !strings.HasPrefix(profile.Website, "https://") ||
				address.Hostname() == "" || address.User != nil || strings.ContainsAny(profile.Website, "\\ \t\r\n") {
				return nil, fmt.Errorf("invalid supplier website for group %q", group)
			}
		}
		profile.Icon = strings.TrimSpace(profile.Icon)
		if profile.Icon != "" && !isLobeIcon(profile.Icon) {
			address, err := url.Parse(profile.Icon)
			if err != nil || address.Hostname() == "" || (address.Scheme != "https" && address.Scheme != "http") {
				return nil, fmt.Errorf("invalid supplier icon for group %q", group)
			}
		}
		next[group] = profile
	}
	if len(skippedGroups) > 0 {
		slices.Sort(skippedGroups)
		common.SysLog(common.LogText("skipping supplier profiles for unknown groups: %q", skippedGroups))
	}
	return next, nil
}
