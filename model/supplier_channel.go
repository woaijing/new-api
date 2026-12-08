package model

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const SupplierChannelPolicyOption = "supplier_setting.channels"

type SupplierChannelPolicy struct {
	MaxKeys         int      `json:"max_keys"`
	MaxChannels     int      `json:"max_channels"`
	WritesPerMinute int      `json:"writes_per_minute"`
	Types           []int    `json:"types"`
	AllowHTTP       bool     `json:"allow_http"`
	ExemptHosts     []string `json:"exempt_hosts"`
}

var supplierChannelPolicy atomic.Pointer[SupplierChannelPolicy]

// SupplierChannelCandidateTypes contains adaptors compatible with the protected
// supplier HTTP transport and address-plus-key configuration.
func SupplierChannelCandidateTypes() []int {
	return []int{
		constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic, constant.ChannelTypeOpenRouter,
		constant.ChannelTypeGemini, constant.ChannelTypeMoonshot, constant.ChannelTypeSiliconFlow,
		constant.ChannelTypeMistral, constant.ChannelTypeDeepSeek, constant.ChannelTypeXai,
		constant.ChannelTypeSub2API, constant.ChannelTypeNewAPI,
	}
}

func defaultSupplierChannelPolicy() SupplierChannelPolicy {
	return SupplierChannelPolicy{MaxKeys: 20, MaxChannels: 50, WritesPerMinute: 30, Types: []int{
		constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic, constant.ChannelTypeGemini,
	}, ExemptHosts: []string{}}
}

func GetSupplierChannelPolicy() SupplierChannelPolicy {
	if policy := supplierChannelPolicy.Load(); policy != nil {
		return *policy
	}
	return defaultSupplierChannelPolicy()
}

func parseSupplierChannelPolicy(raw string) (SupplierChannelPolicy, error) {
	policy := defaultSupplierChannelPolicy()
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") || common.UnmarshalJsonStr(raw, &policy) != nil ||
		policy.MaxKeys < 1 || policy.MaxKeys > 100 || policy.MaxChannels < 1 || policy.WritesPerMinute < 1 {
		return policy, ErrSupplierTerms
	}
	supported := SupplierChannelCandidateTypes()
	for _, channelType := range policy.Types {
		if !slices.Contains(supported, channelType) {
			return policy, ErrSupplierTerms
		}
	}
	for i, host := range policy.ExemptHosts {
		host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if host == "" || strings.ContainsAny(host, "/@*?#") {
			return policy, ErrSupplierTerms
		}
		policy.ExemptHosts[i] = host
	}
	return policy, nil
}

// MutateSupplierChannel serializes the supplier quota with creation and rechecks
// the supplier state under the same lock used by onboarding.
func MutateSupplierChannel(supplierID, channelID int, admin bool, mutate func(*Channel) error) (*Channel, error) {
	channel := &Channel{}
	if channelID != 0 {
		lock := GetChannelPollingLock(channelID)
		lock.Lock()
		defer lock.Unlock()
	}
	err := DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).Transaction(func(tx *gorm.DB) error {
		var supplier Supplier
		if err := lockForUpdate(tx).First(&supplier, supplierID).Error; err != nil {
			return err
		}
		if (!admin && supplier.Status != SupplierActive) || supplier.GroupName == nil {
			return ErrSupplierForbidden
		}
		query := tx.Where("supplier_id = ?", supplierID)
		if channelID != 0 {
			if err := lockForUpdate(query).First(channel, channelID).Error; err != nil {
				return err
			}
		} else {
			var count int64
			if err := query.Model(&Channel{}).Count(&count).Error; err != nil {
				return err
			}
			if count >= int64(GetSupplierChannelPolicy().MaxChannels) {
				return ErrSupplierConflict
			}
			channel.Status = common.ChannelStatusManuallyDisabled
			channel.CreatedTime = common.GetTimestamp()
			autoBan := 0
			channel.AutoBan = &autoBan
		}
		if mutate == nil {
			if err := tx.Where("channel_id = ?", channelID).Delete(&Ability{}).Error; err != nil {
				return err
			}
			return tx.Delete(channel).Error
		}
		if err := mutate(channel); err != nil {
			return err
		}
		channel.SupplierID = &supplierID
		channel.Group = *supplier.GroupName
		channel.SupplierRevision++
		if err := tx.Save(channel).Error; err != nil {
			return err
		}
		if channelID == 0 {
			if err := recordSupplierChannelOwners(tx, []Channel{*channel}); err != nil {
				return err
			}
		}
		return channel.UpdateAbilities(tx)
	})
	if err == nil {
		if channelID != 0 && (mutate == nil || channel.Status != common.ChannelStatusEnabled) {
			channelCacheReloadLock.Lock()
			CacheUpdateChannelStatus(channelID, common.ChannelStatusManuallyDisabled)
			channelCacheReloadLock.Unlock()
		}
		scheduleSupplierChannelReload()
	}
	return channel, err
}

// disableSupplierChannelKey serializes changes to key statuses with supplier
// edits and site-level stops, including changes made by another node.
func disableSupplierChannelKey(id int, usingKey string) bool {
	lock := GetChannelPollingLock(id)
	lock.Lock()
	defer lock.Unlock()

	var channel Channel
	changed := false
	err := DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx.Where("supplier_id IS NOT NULL")).First(&channel, id).Error; err != nil {
			return err
		}
		if channel.Status != common.ChannelStatusEnabled || channel.SupplierAdminDisabled || !channel.ChannelInfo.IsMultiKey {
			return nil
		}
		index := slices.Index(channel.GetKeys(), usingKey)
		if index < 0 {
			return nil
		}
		if status, exists := channel.ChannelInfo.MultiKeyStatusList[index]; exists && status != common.ChannelStatusEnabled {
			return nil
		}
		handlerMultiKeyUpdate(&channel, usingKey, common.ChannelStatusAutoDisabled, "Upstream rejected the key")
		channel.SupplierRevision++
		changed = true
		if err := tx.Model(&channel).Updates(map[string]any{
			"status": channel.Status, "channel_info": channel.ChannelInfo,
			"other_info": channel.OtherInfo, "supplier_revision": channel.SupplierRevision,
		}).Error; err != nil {
			return err
		}
		if channel.Status == common.ChannelStatusAutoDisabled {
			return tx.Model(&Ability{}).Where("channel_id = ?", id).Update("enabled", false).Error
		}
		return nil
	})
	if err != nil || !changed {
		return false
	}
	if common.MemoryCacheEnabled {
		channelCacheReloadLock.Lock()
		updateSupplierKeyStatusCache(&channel)
		channelCacheReloadLock.Unlock()
	}
	scheduleSupplierChannelReload()
	return true
}

var supplierChannelNodeSync atomic.Bool

// UseNodeSyncForSupplierChannels enables the registered channels worker to
// reload this node along with its peers after each coalesced notification.
func UseNodeSyncForSupplierChannels() {
	supplierChannelNodeSync.Store(true)
}

var supplierReload struct {
	sync.Mutex
	pending bool
}

func scheduleSupplierChannelReload() {
	supplierReload.Lock()
	defer supplierReload.Unlock()
	if supplierReload.pending {
		return
	}
	supplierReload.pending = true
	time.AfterFunc(2*time.Second, func() {
		supplierReload.Lock()
		supplierReload.pending = false
		supplierReload.Unlock()
		if supplierChannelNodeSync.Load() {
			if err := addSyncTask(DB, SyncTopicChannels); err != nil {
				common.SysError(common.LogText("failed to bump sync topic %s: %v", SyncTopicChannels, err))
				scheduleSupplierChannelReload()
			}
			return
		}
		if err := ReloadChannelCache(); err != nil {
			scheduleSupplierChannelReload()
		}
	})
}

// SetSupplierChannelAdminStatus records a site-level stop even if the channel
// was already disabled. Clearing it still requires the supplier's next probe.
func SetSupplierChannelAdminStatus(id int, status int) (changed, supplierEnableRequired bool, err error) {
	err = DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := lockForUpdate(tx.Where("supplier_id IS NOT NULL")).First(&channel, id).Error; err != nil {
			return err
		}
		disabled := status != common.ChannelStatusEnabled
		supplierEnableRequired = !disabled && (channel.SupplierAdminDisabled || channel.Status != common.ChannelStatusEnabled)
		if channel.SupplierAdminDisabled == disabled && (!disabled || channel.Status == common.ChannelStatusManuallyDisabled) {
			return nil
		}
		changed = true
		channel.SupplierAdminDisabled = disabled
		channel.Status = common.ChannelStatusManuallyDisabled
		channel.SupplierRevision++
		if err := tx.Save(&channel).Error; err != nil {
			return err
		}
		return channel.UpdateAbilities(tx)
	})
	if err == nil && changed {
		channelCacheReloadLock.Lock()
		CacheUpdateChannelStatus(id, common.ChannelStatusManuallyDisabled)
		channelCacheReloadLock.Unlock()
	}
	return err == nil && changed, err == nil && supplierEnableRequired, err
}

// AllowSupplierChannelWrite enforces one window across all application nodes.
func AllowSupplierChannelWrite(supplierID int, now time.Time) (bool, error) {
	allowed := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var supplier Supplier
		if err := lockForUpdate(tx).Select("id", "status", "channel_write_minute", "channel_write_count").
			First(&supplier, supplierID).Error; err != nil {
			return err
		}
		if supplier.Status != SupplierActive {
			return ErrSupplierForbidden
		}
		minute := max(now.Unix()/60, supplier.ChannelWriteMinute)
		if minute > supplier.ChannelWriteMinute {
			supplier.ChannelWriteCount = 0
		}
		if supplier.ChannelWriteCount >= GetSupplierChannelPolicy().WritesPerMinute {
			return nil
		}
		allowed = true
		return tx.Model(&supplier).UpdateColumns(map[string]any{
			"channel_write_minute": minute,
			"channel_write_count":  supplier.ChannelWriteCount + 1,
		}).Error
	})
	return allowed, err
}

// MutateChannelTagSelection keeps tag-based writes on site-owned channels.
// Batch assignment by explicit ID may also set the site's tag on supplier
// channels. Rebuild abilities using the same transaction as the channel write.
func MutateChannelTagSelection(tag string, ids []int, updates map[string]any) (changed []int, skipped int, err error) {
	err = DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).Transaction(func(tx *gorm.DB) error {
		query := tx.Model(&Channel{})
		if len(ids) > 0 {
			query = query.Where("id IN ?", ids)
		} else {
			query = query.Where("tag = ?", tag)
		}
		var channels []Channel
		if err := lockForUpdate(query).Omit("key").Order("id").Find(&channels).Error; err != nil {
			return err
		}
		for _, channel := range channels {
			if len(ids) == 0 && channel.SupplierID != nil {
				skipped++
				continue
			}
			if updates["status"] == common.ChannelStatusManuallyDisabled &&
				channel.GetOtherInfo()["status_reason"] == ChannelStatusReasonAllKeysDisabled {
				info := channel.GetOtherInfo()
				info["status_reason"] = "manual tag operation"
				info["status_time"] = common.GetTimestamp()
				channel.SetOtherInfo(info)
				if err := tx.Model(&channel).Update("other_info", channel.OtherInfo).Error; err != nil {
					return err
				}
			}
			if len(updates) == 0 {
				continue
			}
			if err := tx.Model(&channel).Updates(updates).Error; err != nil {
				return err
			}
			if err := tx.Omit("key").First(&channel, channel.Id).Error; err != nil {
				return err
			}
			if err := channel.UpdateAbilities(tx); err != nil {
				return err
			}
			changed = append(changed, channel.Id)
		}
		return nil
	})
	if err == nil && len(changed) > 0 {
		BumpSyncTopic(SyncTopicChannels)
	}
	return changed, skipped, err
}
