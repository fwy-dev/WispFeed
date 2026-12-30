// 只为本地造数账号准备短效 JWT，避免将 bcrypt 登录耗时混入信息流压测。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/platform/benchdb"
	"github.com/fwy-dev/WispFeed/internal/platform/postgres"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	dsn, marker := os.Getenv("DATABASE_URL"), os.Getenv("BENCH_MARKER")
	if err := benchdb.Validate(dsn, marker); err != nil {
		return err
	}
	tokens, err := auth.NewTokens(os.Getenv("JWT_SECRET"))
	if err != nil {
		return err
	}
	ctx := context.Background()
	db, pool, err := postgres.Connect(ctx, dsn, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := benchdb.Verify(db, marker); err != nil {
		return err
	}
	// 同一批模拟用户共用造数时生成的哈希，排除其他账号及已封禁用户。
	var hash string
	if err := db.Raw("select password_hash from users where id=1 and handle='user1'").Scan(&hash).Error; err != nil {
		return err
	}
	if !auth.CheckPassword(hash, os.Getenv("SEED_PASSWORD")) {
		return errors.New("压测账号不存在或造数凭据不匹配，请确认压测库已造数")
	}
	var ids []int64
	if err := db.Raw("select id from users where password_hash=? and handle='user'||id and status='active' order by id", hash).Scan(&ids).Error; err != nil {
		return err
	}
	fileID, err := benchdb.UsersFile(db)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile("/seed-out/latest.json")
	if err != nil {
		return errors.New("缺少当前入口的造数摘要，请核对压测数据来源")
	}
	if err := checkDataset(raw, len(ids), fileID); err != nil {
		return err
	}
	list := make([]string, len(ids))
	for i, id := range ids {
		if id != int64(i+1) {
			return errors.New("压测账号编号不连续")
		}
		signed, err := tokens.Issue(id)
		if err != nil {
			return err
		}
		list[i] = signed.Token
	}
	file, err := os.CreateTemp("load", ".tokens-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := json.NewEncoder(file).Encode(list); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), "load/tokens.json")
}

func checkDataset(raw []byte, count int, fileID int64) error {
	var summary struct {
		Users     int   `json:"users"`
		UsersFile int64 `json:"users_filenode"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil || count < 1000 || summary.Users != count {
		return errors.New("造数摘要与实际可用账号数量不符，拒绝签发压测令牌")
	}
	if summary.UsersFile == 0 {
		// 兼容既有隔离库，不能为了升级工具而要求重置已有数据。
		fmt.Fprintln(os.Stderr, "旧版摘要仅核对了账号数量，无法区分同规模重置")
	} else if summary.UsersFile != fileID {
		return errors.New("用户表已被重置或重写，摘要已过期，请核对造数入口")
	}
	return nil
}
