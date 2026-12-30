package state

import (
	"errors"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

// WxComAccountDraft 是企业微信账号 Inspector 中的配置。
type WxComAccountDraft struct {
	OriginalID       string
	New              bool
	ID               string
	Enabled          bool
	BotID            string
	Secret           string
	SecretConfigured bool
	ClearSecret      bool
	AllowedIDs       string
	DefaultAgent     string
	DigitalTwin      bool
	Mode             string
	OfflineFallback  string
	PrivateChatOnly  bool
	AllowedSenders   string
	UserMap          map[string]string
	FixedUser        string
}

// ChannelsDraft 是 Channel 模块尚未保存的完整内容。
type ChannelsDraft struct {
	Value              api.ChannelsValue
	Account            WxComAccountDraft
	ClearSecrets       map[string]bool
	Note               string
	FeishuAllowedIDs   string
	TelegramAllowedIDs string
	WhatsAppAllowedIDs string
	CLIAllowedIDs      string
}

// ChannelPage 是 Channel 模块的列表、编辑器和发布状态。
type ChannelPage struct {
	Loaded            bool
	Loading           bool
	ActiveRevision    uint64
	RunningRevision   uint64
	WorkingRevision   uint64
	PendingRestart    bool
	Value             api.ChannelsValue
	Draft             ChannelsDraft
	AgentOptions      []string
	ChannelOptions    []string
	ConfiguredSecrets map[string]bool
	Tab               int
	SelectedAccount   string
	SelectedBinding   int
	CandidateRevision uint64
	Dirty             bool
	Busy              bool
	Err               string
	FieldErrors       []api.ErrorField
	Notice            string
}

func (s *Store) ChannelsLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.channels.Loaded
}

func (s *Store) BeginChannelsLoad() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.channels.Loading || s.channels.Busy {
		return false
	}
	s.channels.Loading = true
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	return true
}

func (s *Store) FinishChannels(snapshot api.ChannelsSnapshot, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels.Loading = false
	if err != nil {
		s.channels.Err = err.Error()
		return
	}
	value := sanitizeChannelsValue(snapshot.Value)
	s.channels.Loaded = true
	s.channels.ActiveRevision = snapshot.ActiveRevision
	s.channels.RunningRevision = snapshot.RunningRevision
	s.channels.WorkingRevision = snapshot.WorkingRevision
	s.channels.PendingRestart = snapshot.PendingRestart
	s.channels.Value = value
	s.channels.Draft = newChannelsDraft(value)
	s.channels.AgentOptions = append([]string(nil), snapshot.AgentOptions...)
	s.channels.ChannelOptions = append([]string(nil), snapshot.ChannelOptions...)
	s.channels.ConfiguredSecrets = secretSet(snapshot.ConfiguredSecrets)
	s.channels.CandidateRevision = candidateRevision(snapshot.ActiveRevision, snapshot.WorkingRevision)
	s.channels.SelectedBinding = 0
	s.channels.Dirty = false
	s.channels.Busy = false
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	s.channels.Notice = ""

	selected := s.channels.SelectedAccount
	if _, ok := value.Channels.WxCom.Accounts[selected]; !ok {
		selected = firstWxComAccount(value.Channels.WxCom.Accounts)
	}
	s.selectWxComLocked(selected)
}

func (s *Store) SetChannelTab(tab int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels.Tab = tab
}

func (s *Store) SelectWxComAccount(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.channels.Draft.Value.Channels.WxCom.Accounts[id]; !ok {
		return
	}
	s.selectWxComLocked(id)
	s.channels.Dirty = s.channelsDirtyLocked()
}

func (s *Store) NewWxComAccount() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels.SelectedAccount = ""
	s.channels.Draft.Account = WxComAccountDraft{
		New:             true,
		Enabled:         true,
		Mode:            api.DigitalTwinModeRead,
		OfflineFallback: api.DigitalTwinOfflineFallbackAgent,
		PrivateChatOnly: true,
	}
	s.channels.Dirty = true
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	s.channels.Notice = ""
}

func (s *Store) DeleteWxComAccount(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	accounts := s.channels.Draft.Value.Channels.WxCom.Accounts
	if _, ok := accounts[id]; !ok {
		return
	}
	delete(accounts, id)
	prefix := SecretPath("channels", "wxcom", "accounts", id) + "."
	for path := range s.channels.Draft.ClearSecrets {
		if strings.HasPrefix(path, prefix) {
			delete(s.channels.Draft.ClearSecrets, path)
		}
	}
	s.channels.SelectedAccount = firstWxComAccount(accounts)
	s.selectWxComLocked(s.channels.SelectedAccount)
	s.channels.Dirty = true
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	s.channels.Notice = ""
}

func (s *Store) SelectBinding(index int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= len(s.channels.Draft.Value.Channels.ThreadBindings) {
		return
	}
	s.channels.SelectedBinding = index
}

func (s *Store) NewBinding() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels.Draft.Value.Channels.ThreadBindings = append(
		s.channels.Draft.Value.Channels.ThreadBindings,
		api.ThreadBinding{},
	)
	s.channels.SelectedBinding = len(s.channels.Draft.Value.Channels.ThreadBindings) - 1
	s.channels.Dirty = true
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	s.channels.Notice = ""
}

func (s *Store) DeleteBinding(index int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bindings := s.channels.Draft.Value.Channels.ThreadBindings
	if index < 0 || index >= len(bindings) {
		return
	}
	s.channels.Draft.Value.Channels.ThreadBindings = append(bindings[:index], bindings[index+1:]...)
	if s.channels.SelectedBinding >= len(s.channels.Draft.Value.Channels.ThreadBindings) {
		s.channels.SelectedBinding = len(s.channels.Draft.Value.Channels.ThreadBindings) - 1
	}
	s.channels.Dirty = true
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	s.channels.Notice = ""
}

func (s *Store) DiscardChannelsDraft() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels.Draft = newChannelsDraft(s.channels.Value)
	s.channels.SelectedBinding = 0
	selected := s.channels.SelectedAccount
	if _, ok := s.channels.Value.Channels.WxCom.Accounts[selected]; !ok {
		selected = firstWxComAccount(s.channels.Value.Channels.WxCom.Accounts)
	}
	s.selectWxComLocked(selected)
	s.channels.Dirty = false
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	s.channels.Notice = ""
}

func (s *Store) UpdateChannelsDraft(draft ChannelsDraft) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels.Draft = cloneChannelsDraft(draft)
	s.channels.Dirty = s.channelsDirtyLocked()
}

func (s *Store) BeginChannelAction() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.channels.Busy || s.channels.Loading {
		return false
	}
	s.channels.Busy = true
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	s.channels.Notice = ""
	return true
}

func (s *Store) FinishChannelsSave(
	result api.ModuleSaveResult,
	value api.ChannelsValue,
	secrets map[string]string,
	clearSecrets []string,
	selectedAccount string,
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for path := range secrets {
		s.channels.ConfiguredSecrets[path] = true
	}
	for _, path := range clearSecrets {
		delete(s.channels.ConfiguredSecrets, path)
	}
	configuredAccounts := make([]string, 0, len(value.Channels.WxCom.Accounts))
	for id := range value.Channels.WxCom.Accounts {
		path := SecretPath("channels", "wxcom", "accounts", id, "secret")
		if s.channels.ConfiguredSecrets[path] {
			configuredAccounts = append(configuredAccounts, path)
		}
	}
	for path := range s.channels.ConfiguredSecrets {
		if strings.HasPrefix(path, "channels.wxcom.accounts.") {
			delete(s.channels.ConfiguredSecrets, path)
		}
	}
	for _, path := range configuredAccounts {
		s.channels.ConfiguredSecrets[path] = true
	}
	s.channels.ActiveRevision = result.ActiveRevision
	s.channels.RunningRevision = result.RunningRevision
	s.channels.WorkingRevision = result.Revision
	s.channels.PendingRestart = result.PendingRestart
	s.channels.Value = cloneChannelsValue(value)
	s.channels.Draft = newChannelsDraft(value)
	s.channels.CandidateRevision = result.Revision
	s.channels.Dirty = false
	s.channels.Busy = false
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	s.channels.Notice = "已生成候选版本 v" + strconv.FormatUint(result.Revision, 10)

	if _, ok := value.Channels.WxCom.Accounts[selectedAccount]; ok {
		s.channels.SelectedAccount = selectedAccount
	}
	if _, ok := value.Channels.WxCom.Accounts[s.channels.SelectedAccount]; !ok {
		s.channels.SelectedAccount = firstWxComAccount(value.Channels.WxCom.Accounts)
	}
	s.selectWxComLocked(s.channels.SelectedAccount)
}

func (s *Store) FinishChannelsActivate(result api.ActivationResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateModuleViewsExceptLocked(
		PageChannels,
		result.ActiveRevision,
		result.RunningRevision,
		result.PendingRestart,
	)
	s.channels.ActiveRevision = result.ActiveRevision
	s.channels.RunningRevision = result.RunningRevision
	s.channels.WorkingRevision = result.ActiveRevision
	s.channels.PendingRestart = result.PendingRestart
	s.channels.CandidateRevision = 0
	s.channels.Dirty = false
	s.channels.Busy = false
	s.channels.Err = ""
	s.channels.FieldErrors = nil
	s.channels.Notice = activationNotice(result)
}

func (s *Store) FailChannelAction(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels.Busy = false
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		s.channels.Err = apiErr.Error()
		s.channels.FieldErrors = append([]api.ErrorField(nil), apiErr.Fields...)
		return
	}
	s.channels.Err = err.Error()
	s.channels.FieldErrors = nil
}

func (s *Store) selectWxComLocked(id string) {
	s.channels.SelectedAccount = id
	account, ok := s.channels.Draft.Value.Channels.WxCom.Accounts[id]
	if !ok {
		s.channels.Draft.Account = WxComAccountDraft{}
		return
	}
	s.channels.Draft.Account = wxComAccountDraft(
		id,
		account,
		s.channels.ConfiguredSecrets[SecretPath("channels", "wxcom", "accounts", id, "secret")],
	)
}

func (s *Store) channelsDirtyLocked() bool {
	if !sameChannelsValue(s.channels.Value, s.channels.Draft.Value) {
		return true
	}
	if channelSecretDraftPresent(s.channels.Draft) {
		return true
	}
	if anyClearSecret(s.channels.Draft.ClearSecrets) {
		return true
	}
	account := s.channels.Draft.Account
	if account.New {
		return true
	}
	if account.ClearSecret {
		return true
	}
	if account.OriginalID == "" {
		return false
	}
	original, ok := s.channels.Value.Channels.WxCom.Accounts[account.OriginalID]
	if !ok {
		return true
	}
	return !reflect.DeepEqual(
		sanitizeWxComAccount(wxComAccountValue(account, original)),
		sanitizeWxComAccount(original),
	)
}

func channelSecretDraftPresent(draft ChannelsDraft) bool {
	channels := draft.Value.Channels
	return channels.Telegram.Token != "" ||
		channels.WhatsApp.BridgeURL != "" ||
		channels.Feishu.AppSecret != "" ||
		channels.Feishu.EncryptKey != "" ||
		channels.Feishu.VerificationToken != "" ||
		draft.Account.Secret != ""
}

func cloneChannelsDraft(draft ChannelsDraft) ChannelsDraft {
	cloned := draft
	cloned.Value = cloneChannelsValue(draft.Value)
	cloned.Account = cloneWxComAccountDraft(draft.Account)
	cloned.ClearSecrets = cloneBoolMap(draft.ClearSecrets)
	return cloned
}

func newChannelsDraft(value api.ChannelsValue) ChannelsDraft {
	value = cloneChannelsValue(value)
	return ChannelsDraft{
		Value:              value,
		ClearSecrets:       make(map[string]bool),
		FeishuAllowedIDs:   joinList(value.Channels.Feishu.AllowedIDs),
		TelegramAllowedIDs: joinList(value.Channels.Telegram.AllowedIDs),
		WhatsAppAllowedIDs: joinList(value.Channels.WhatsApp.AllowedIDs),
		CLIAllowedIDs:      joinList(value.Channels.CLI.AllowedIDs),
	}
}

func cloneChannelsValue(value api.ChannelsValue) api.ChannelsValue {
	channels := value.Channels
	channels.Telegram.AllowedIDs = append([]string(nil), channels.Telegram.AllowedIDs...)
	channels.Telegram.Accounts = cloneAccountMap(channels.Telegram.Accounts)
	channels.WhatsApp.AllowedIDs = append([]string(nil), channels.WhatsApp.AllowedIDs...)
	channels.WhatsApp.Accounts = cloneAccountMap(channels.WhatsApp.Accounts)
	channels.Feishu.AllowedIDs = append([]string(nil), channels.Feishu.AllowedIDs...)
	channels.Feishu.Accounts = cloneAccountMap(channels.Feishu.Accounts)
	channels.CLI.AllowedIDs = append([]string(nil), channels.CLI.AllowedIDs...)
	channels.WxCom.Accounts = cloneWxComAccountMap(channels.WxCom.Accounts)
	channels.ThreadBindings = append([]api.ThreadBinding(nil), channels.ThreadBindings...)
	return api.ChannelsValue{Channels: channels}
}

func cloneAccountMap(values map[string]api.Account) map[string]api.Account {
	if values == nil {
		return nil
	}
	result := make(map[string]api.Account, len(values))
	for name, account := range values {
		account.AllowedIDs = append([]string(nil), account.AllowedIDs...)
		result[name] = account
	}
	return result
}

func cloneWxComAccountMap(values map[string]api.WxComAccount) map[string]api.WxComAccount {
	if values == nil {
		return nil
	}
	result := make(map[string]api.WxComAccount, len(values))
	for name, account := range values {
		result[name] = cloneWxComAccount(account)
	}
	return result
}

func cloneWxComAccount(account api.WxComAccount) api.WxComAccount {
	account.AllowedIDs = append([]string(nil), account.AllowedIDs...)
	if account.DigitalTwin != nil {
		twin := *account.DigitalTwin
		if twin.PrivateChatOnly != nil {
			value := *twin.PrivateChatOnly
			twin.PrivateChatOnly = &value
		}
		twin.AllowedSenders = append([]string(nil), twin.AllowedSenders...)
		if twin.UserMap != nil {
			twin.UserMap = cloneStringMap(twin.UserMap)
		}
		account.DigitalTwin = &twin
	}
	return account
}

func cloneWxComAccountDraft(draft WxComAccountDraft) WxComAccountDraft {
	if draft.UserMap != nil {
		draft.UserMap = cloneStringMap(draft.UserMap)
	}
	return draft
}

func sanitizeChannelsValue(value api.ChannelsValue) api.ChannelsValue {
	value = cloneChannelsValue(value)
	channels := &value.Channels
	channels.Telegram.Token = ""
	channels.WhatsApp.BridgeURL = ""
	channels.Feishu.AppSecret = ""
	channels.Feishu.EncryptKey = ""
	channels.Feishu.VerificationToken = ""
	for name, account := range channels.Telegram.Accounts {
		account.Token = ""
		channels.Telegram.Accounts[name] = account
	}
	for name, account := range channels.WhatsApp.Accounts {
		account.Token = ""
		account.BridgeURL = ""
		channels.WhatsApp.Accounts[name] = account
	}
	for name, account := range channels.Feishu.Accounts {
		account.Token = ""
		account.AppSecret = ""
		account.EncryptKey = ""
		account.VerificationToken = ""
		channels.Feishu.Accounts[name] = account
	}
	for name, account := range channels.WxCom.Accounts {
		account.Secret = ""
		channels.WxCom.Accounts[name] = account
	}
	return value
}

func sanitizeWxComAccount(account api.WxComAccount) api.WxComAccount {
	account.Secret = ""
	if account.DigitalTwin != nil {
		twin := *account.DigitalTwin
		if twin.Mode == "" {
			twin.Mode = api.DigitalTwinModeRead
		}
		if twin.OfflineFallback == "" {
			twin.OfflineFallback = api.DigitalTwinOfflineFallbackAgent
		}
		account.DigitalTwin = &twin
	}
	return account
}

func sameChannelsValue(left, right api.ChannelsValue) bool {
	return reflect.DeepEqual(sanitizeChannelsValue(left), sanitizeChannelsValue(right))
}

func anyClearSecret(values map[string]bool) bool {
	for _, clear := range values {
		if clear {
			return true
		}
	}
	return false
}

func wxComAccountDraft(id string, account api.WxComAccount, secretConfigured bool) WxComAccountDraft {
	draft := WxComAccountDraft{
		OriginalID:       id,
		ID:               id,
		Enabled:          account.Enabled,
		BotID:            account.BotID,
		SecretConfigured: secretConfigured,
		AllowedIDs:       joinList(account.AllowedIDs),
		DefaultAgent:     account.DefaultAgent,
		Mode:             api.DigitalTwinModeRead,
		OfflineFallback:  api.DigitalTwinOfflineFallbackAgent,
		PrivateChatOnly:  true,
	}
	if account.DigitalTwin != nil {
		draft.DigitalTwin = account.DigitalTwin.Enabled
		if account.DigitalTwin.Mode != "" {
			draft.Mode = account.DigitalTwin.Mode
		}
		if account.DigitalTwin.OfflineFallback != "" {
			draft.OfflineFallback = account.DigitalTwin.OfflineFallback
		}
		draft.AllowedSenders = joinList(account.DigitalTwin.AllowedSenders)
		if account.DigitalTwin.PrivateChatOnly != nil {
			draft.PrivateChatOnly = *account.DigitalTwin.PrivateChatOnly
		}
		if account.DigitalTwin.UserMap != nil {
			draft.UserMap = cloneStringMap(account.DigitalTwin.UserMap)
		}
		draft.FixedUser = account.DigitalTwin.FixedUser
	}
	return draft
}

func wxComAccountValue(draft WxComAccountDraft, original api.WxComAccount) api.WxComAccount {
	account := original
	account.Enabled = draft.Enabled
	account.BotID = draft.BotID
	account.AllowedIDs = splitList(draft.AllowedIDs)
	if len(account.AllowedIDs) == 0 && len(original.AllowedIDs) == 0 {
		account.AllowedIDs = original.AllowedIDs
	}
	account.DefaultAgent = draft.DefaultAgent
	if draft.DigitalTwin || original.DigitalTwin != nil || len(draft.AllowedSenders) > 0 ||
		len(draft.UserMap) > 0 || draft.FixedUser != "" {
		var privateOnly *bool
		if !draft.PrivateChatOnly || (original.DigitalTwin != nil &&
			original.DigitalTwin.PrivateChatOnly != nil) {
			value := draft.PrivateChatOnly
			privateOnly = &value
		}
		var userMap map[string]string
		if draft.UserMap != nil {
			userMap = cloneStringMap(draft.UserMap)
		}
		allowedSenders := splitList(draft.AllowedSenders)
		if original.DigitalTwin != nil && len(allowedSenders) == 0 &&
			len(original.DigitalTwin.AllowedSenders) == 0 {
			allowedSenders = original.DigitalTwin.AllowedSenders
		}
		offlineFallback := draft.OfflineFallback
		if offlineFallback == "" {
			offlineFallback = api.DigitalTwinOfflineFallbackAgent
		}
		account.DigitalTwin = &api.DigitalTwin{
			Enabled:         draft.DigitalTwin,
			Mode:            draft.Mode,
			OfflineFallback: offlineFallback,
			PrivateChatOnly: privateOnly,
			AllowedSenders:  allowedSenders,
			UserMap:         userMap,
			FixedUser:       draft.FixedUser,
		}
	}
	return account
}

func joinList(values []string) string {
	return strings.Join(values, "\n")
}

func splitList(value string) []string {
	var result []string
	for _, line := range strings.FieldsFunc(value, func(r rune) bool {
		return r == '\n' || r == ',' || r == '\r'
	}) {
		if line = strings.TrimSpace(line); line != "" {
			result = append(result, line)
		}
	}
	return result
}

func firstWxComAccount(accounts map[string]api.WxComAccount) string {
	names := make([]string, 0, len(accounts))
	for name := range accounts {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}
