package delegation

import "errors"

var (
	// ErrDelegationDisabled 数字分身总开关未启用。
	ErrDelegationDisabled = errors.New("delegation disabled")
	// ErrIdentityInvalid 来源用户身份无效或无法映射。
	ErrIdentityInvalid = errors.New("delegation identity invalid")
	// ErrTargetUnavailable 当前用户没有可用的在线执行器。
	ErrTargetUnavailable = errors.New("delegation target unavailable")
	// ErrContentRequired 委派任务缺少正文。
	ErrContentRequired = errors.New("delegation content required")
)
