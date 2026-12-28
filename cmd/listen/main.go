// 监听 /live 事件流，支持断线重连和事件计数
//
// 示例：listen 16726 输出事件，listen -count 1 每秒计数，listen -count -nap 60s 1 模拟慢读
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"time"
)

var (
	base  = flag.String("url", "http://localhost:8080", "where the API is")
	count = flag.Bool("count", false, "print a counter once a second, not every event")
	nap   = flag.Duration("nap", 0, "open the stream, and read nothing for this long")

	open, events atomic.Int64
	first, last  atomic.Int64 // 本秒首尾事件到达的纳秒时间
)

func main() {
	flag.Parse()
	if flag.NArg() == 0 || os.Getenv("SEED_PASSWORD") == "" {
		fmt.Fprintln(os.Stderr, "usage: SEED_PASSWORD=... listen [-count] [-nap 60s] [-url base] <user id>...")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	for _, user := range flag.Args() {
		go stream(user)
		time.Sleep(time.Millisecond) // 分散客户端建立连接的时间
	}
	if !*count {
		<-ctx.Done()
		return
	}
	var streams, before int64 = -1, 0
	tick := time.NewTicker(time.Second)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := events.Load()
		if open.Load() == streams && now == before {
			continue // 本轮没有新事件
		}
		streams = open.Load()
		line := fmt.Sprintf("streams %-5d events %-6d", streams, now)
		if now > before {
			took := time.Duration(last.Load() - first.Swap(0)).Round(time.Millisecond)
			line += fmt.Sprintf(" +%d in %v", now-before, took)
		}
		fmt.Println(line)
		before = now
	}
}

// 使用造数账号正常登录，连接中断时复用仍然有效的 JWT。
func login(user string) (string, error) {
	body, err := json.Marshal(map[string]string{"handle": "user" + user, "password": os.Getenv("SEED_PASSWORD")})
	if err != nil {
		return "", err
	}
	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.Post(*base+"/login", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("login: %s", res.Status)
	}
	var data struct{ Token string }
	err = json.NewDecoder(res.Body).Decode(&data)
	return data.Token, err
}

// 维持用户的事件流，断开一秒后重连
func stream(user string) {
	lastID, token := "", ""
	for {
		if token == "" {
			var err error
			token, err = login(user)
			if err != nil {
				say(user, "login failed: %v", err)
				time.Sleep(5 * time.Second)
				continue
			}
		}
		req, _ := http.NewRequest("GET", *base+"/live", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if lastID != "" {
			req.Header.Set("Last-Event-ID", lastID)
		}
		res, err := http.DefaultClient.Do(req)
		switch {
		case err != nil:
			say(user, "no answer: %v", err)
		case res.StatusCode == http.StatusUnauthorized:
			token = ""
			res.Body.Close()
		case res.StatusCode != http.StatusOK:
			say(user, "the server said %s", res.Status)
			res.Body.Close()
		default:
			open.Add(1)
			lastID = read(user, res, lastID)
			open.Add(-1)
			res.Body.Close()
			say(user, "the stream ended. Back in a second, with Last-Event-ID %q", lastID)
		}
		time.Sleep(time.Second)
	}
}

// 打印或统计事件，返回最后收到的事件 ID
func read(user string, res *http.Response, lastID string) string {
	if *nap > 0 {
		fmt.Printf("%-6s connected, and reading nothing for %v\n", user, *nap)
		time.Sleep(*nap)
		defer func() {
			fmt.Printf("%-6s read %d events, and then the stream ended\n", user, events.Load())
			os.Exit(0)
		}()
	}
	var id, kind, data string
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() {
		field, value, _ := strings.Cut(lines.Text(), ": ")
		switch field {
		case "id":
			id = value
		case "event":
			kind = value
		case "data":
			data = value
		case "": // 空行结束一个事件，冒号开头的行是注释
			if kind == "" {
				if !*count && strings.HasPrefix(lines.Text(), ":") {
					say(user, "%s", strings.TrimPrefix(lines.Text(), ": "))
				}
				continue
			}
			if id != "" {
				lastID = id
			}
			now := time.Now().UnixNano()
			first.CompareAndSwap(0, now)
			last.Store(now)
			events.Add(1)
			say(user, "%-5s %-6s %s", kind, id, data)
			id, kind, data = "", "", ""
		}
	}
	if err := lines.Err(); err != nil {
		say(user, "the stream broke: %v", err)
	}
	return lastID
}

// 非计数模式下每条事件输出一行
func say(user, format string, args ...any) {
	if !*count {
		fmt.Printf("%-6s %s\n", user, fmt.Sprintf(format, args...))
	}
}
