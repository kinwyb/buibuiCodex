package edp

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kinwyb/buibuiCodex/mcp/models"
)

// GetUserInfo 使用 token 查询当前登录用户信息。
func GetUserInfo(token string) (*models.UserInfo, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("token 为空")
	}

	result, err := DoClient[models.UserInfo](
		NewRequest(http.MethodGet, "/login/userInfo", WithToken(token)),
	)
	if err != nil {
		return nil, fmt.Errorf("获取用户信息失败: %w", err)
	}
	if !result.Data.RequestSucc {
		return nil, errors.New("获取用户信息失败")
	}
	return &result.Data, nil
}

// Userlogin 调用 /login 接口获取新 token。
func Userlogin(userID string, password string) (string, error) {
	realpassword := hex.EncodeToString([]byte(password))
	req := NewRequest(http.MethodPost, "/login", WithQueryParams(map[string]string{
		"username": userID,
		"password": realpassword,
	}))
	result, err := DoClient[string](req)
	if err != nil {
		return "", fmt.Errorf("登录失败: %w", err)
	}

	token := strings.TrimSpace(result.Data)
	// 去除 JSON 字符串的引号
	if len(token) >= 2 && token[0] == '"' && token[len(token)-1] == '"' {
		token = token[1 : len(token)-1]
	}
	if token == "" {
		return "", errors.New("登录返回空 token")
	}
	return token, nil
}

// LoginVerifier 登录校验
type LoginVerifier struct {
}

func (l *LoginVerifier) VerifyLogin(ctx context.Context, username, password string) (userID string, token string, err error) {
	token, err = Userlogin(username, password)
	if err != nil {
		return "", "", err
	}
	userInfo, err := GetUserInfo(token)
	if err != nil {
		return "", "", err
	}
	return userInfo.EmpID, token, nil
}
