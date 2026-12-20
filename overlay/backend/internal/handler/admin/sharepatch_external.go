package admin

import (
	"context"
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/sharepatch"
)

func ExternalAuth(accounts *service.AccountService, tokens *service.OpenAITokenProvider) sharepatch.ExternalAuth {
	return func(ctx context.Context, id int64, workspace string) (string, string, error) {
		a, err := accounts.GetByID(ctx, id)
		if err != nil || a == nil || a.Type != "oauth" || strings.TrimSpace(a.GetChatGPTAccountID()) != workspace || a.ProxyID != nil && a.Proxy == nil {
			return "", "", errors.New("workspace or proxy unavailable")
		}
		proxy := ""
		if a.Proxy != nil {
			proxy = a.Proxy.URL()
		}
		token, err := tokens.GetAccessToken(ctx, a)
		return token, proxy, err
	}
}
