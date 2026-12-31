//go:build !no_google

package google

import (
	"context"
	"errors"
	"fmt"
	"google.golang.org/api/drive/v3"
	"time"
)

var noDesktopClient = errors.New("未找到 Google 桌面客户端。首次登录请用 --client 指定桌面客户端 JSON 路径。")

func checkGoogle(ctx context.Context, a string, s *drive.Service) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	rows, e := storage(ctx, []string{a}, func(context.Context, string) (*drive.Service, error) { return s, nil })
	if e != nil {
		return nil, e
	}
	_, e = s.Files.List().Spaces("drive").Q("'root' in parents and trashed = false").PageSize(1).Fields("files(id)").Context(ctx).Do()
	if e != nil {
		return nil, fmt.Errorf("容量查询成功，但根目录读取失败: %w", apiErr(e))
	}
	return map[string]any{"connected": true, "account": a, "rootReadable": true, "quota": rows[0]}, nil
}
