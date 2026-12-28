package comments_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/comments"
	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/timeline"
)

func TestCommentsRepliesDeleteAndNotifications(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	nSvc := notify.NewService(notify.NewRepository(cfg.DB, cfg.Redis))
	worker := jobs.NewWorker(cfg.DB)
	worker.Handle(timeline.FanOut, cfg.Timelines.RunFanOut)
	worker.Handle(notify.Like, nSvc.RunLike)
	worker.Handle(notify.Comment, nSvc.RunComment)

	req := func(method, path, token, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d (%s), want %d", method, path, w.Code, w.Body.String(), want)
		}
		return w
	}
	signup := func(handle string) string {
		t.Helper()
		var out struct{ Token string }
		w := req("POST", "/users", "", fmt.Sprintf(`{"handle":%q,"password":"test password"}`, handle), 201)
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Token
	}
	settle := func() {
		t.Helper()
		for {
			ok, err := worker.RunOne(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				return
			}
		}
	}

	alice, bob, carol, dave := signup("alice"), signup("bob"), signup("carol"), signup("dave")

	// Alice 发两条帖，用于验证跨帖回复校验和计数
	var post1, post2 struct{ ID int64 }
	json.Unmarshal(req("POST", "/posts", alice, `{"body":"first post"}`, 201).Body.Bytes(), &post1)
	json.Unmarshal(req("POST", "/posts", alice, `{"body":"second post"}`, 201).Body.Bytes(), &post2)

	// 输入校验与不存在的帖子
	for _, body := range []string{`{}`, `{"body":"   "}`, fmt.Sprintf(`{"body":%q}`, strings.Repeat("评", 281))} {
		req("POST", fmt.Sprintf("/posts/%d/comments", post1.ID), bob, body, 400)
	}
	req("POST", "/posts/9999/comments", bob, `{"body":"hello"}`, 404)
	req("GET", "/posts/9999/comments", "", "", 404)

	// Bob 发表一条根评论，Alice 在自己帖子下发表一条根评论
	var root1, root2 comments.Item
	json.Unmarshal(req("POST", fmt.Sprintf("/posts/%d/comments", post1.ID), bob, `{"body":"nice post"}`, 201).Body.Bytes(), &root1)
	json.Unmarshal(req("POST", fmt.Sprintf("/posts/%d/comments", post1.ID), alice, `{"body":"thanks all"}`, 201).Body.Bytes(), &root2)
	if root1.Handle != "bob" || root1.RootID != nil || !root1.CanDelete {
		t.Fatalf("根评论字段异常: %+v", root1)
	}

	// 跨帖回复必须拒绝
	req("POST", fmt.Sprintf("/posts/%d/comments", post2.ID), carol, fmt.Sprintf(`{"body":"wrong post","parent_id":%d}`, root1.ID), 404)

	// Carol 回复 Bob 的根评论，Dave 回复 Carol 的回复（仍扁平挂在 root1 下，但 reply_to 指向 carol）
	var reply1, reply2 comments.Item
	json.Unmarshal(req("POST", fmt.Sprintf("/posts/%d/comments", post1.ID), carol, fmt.Sprintf(`{"body":"agree!","parent_id":%d}`, root1.ID), 201).Body.Bytes(), &reply1)
	json.Unmarshal(req("POST", fmt.Sprintf("/posts/%d/comments", post1.ID), dave, fmt.Sprintf(`{"body":"me too","parent_id":%d}`, reply1.ID), 201).Body.Bytes(), &reply2)
	if reply1.RootID == nil || *reply1.RootID != root1.ID || reply1.ReplyTo != "bob" {
		t.Fatalf("一级回复字段异常: %+v", reply1)
	}
	if reply2.RootID == nil || *reply2.RootID != root1.ID || reply2.ParentID == nil || *reply2.ParentID != reply1.ID || reply2.ReplyTo != "carol" {
		t.Fatalf("二级回复字段异常: %+v", reply2)
	}

	// 帖子详情与列表应反映最新总评论数 4
	var detail posts.Listed
	json.Unmarshal(req("GET", fmt.Sprintf("/posts/%d", post1.ID), "", "", 200).Body.Bytes(), &detail)
	if detail.Comments != 4 {
		t.Fatalf("posts.comments = %d, want 4", detail.Comments)
	}

	// 游客分页浏览根评论（倒序）与回复（正序），游客 can_delete 恒为 false
	var cPage1, cPage2 comments.Page
	wGuest := req("GET", fmt.Sprintf("/posts/%d/comments?limit=1", post1.ID), "", "", 200)
	if wGuest.Header().Get("Vary") != "Authorization" {
		t.Fatal("评论列表缺少 Vary: Authorization")
	}
	json.Unmarshal(wGuest.Body.Bytes(), &cPage1)
	if len(cPage1.Comments) != 1 || cPage1.Comments[0].ID != root2.ID || cPage1.Comments[0].CanDelete || cPage1.NextCursor == nil {
		t.Fatalf("游客根评论第一页异常: %+v", cPage1)
	}
	json.Unmarshal(req("GET", fmt.Sprintf("/posts/%d/comments?limit=1&cursor=%d", post1.ID, *cPage1.NextCursor), "", "", 200).Body.Bytes(), &cPage2)
	if len(cPage2.Comments) != 1 || cPage2.Comments[0].ID != root1.ID || cPage2.Comments[0].ReplyCount != 2 || cPage2.NextCursor != nil {
		t.Fatalf("游客根评论第二页异常: %+v", cPage2)
	}

	// 帖子作者 Alice 查看所有根评论时 can_delete 均为 true；Dave 查看时均为 false
	var aliceList, daveList comments.Page
	json.Unmarshal(req("GET", fmt.Sprintf("/posts/%d/comments", post1.ID), alice, "", 200).Body.Bytes(), &aliceList)
	json.Unmarshal(req("GET", fmt.Sprintf("/posts/%d/comments", post1.ID), dave, "", 200).Body.Bytes(), &daveList)
	if !aliceList.Comments[0].CanDelete || !aliceList.Comments[1].CanDelete {
		t.Fatalf("帖子作者应对全部评论有删除权限: %+v", aliceList.Comments)
	}
	if daveList.Comments[0].CanDelete || daveList.Comments[1].CanDelete {
		t.Fatalf("无关用户不应有删除权限: %+v", daveList.Comments)
	}

	// 回复正序分页；对非根评论查回复返回 404
	var rPage1, rPage2 comments.Page
	json.Unmarshal(req("GET", fmt.Sprintf("/comments/%d/replies?limit=1", root1.ID), "", "", 200).Body.Bytes(), &rPage1)
	if len(rPage1.Comments) != 1 || rPage1.Comments[0].ID != reply1.ID || rPage1.NextCursor == nil {
		t.Fatalf("回复第一页异常: %+v", rPage1)
	}
	json.Unmarshal(req("GET", fmt.Sprintf("/comments/%d/replies?limit=1&cursor=%d", root1.ID, *rPage1.NextCursor), "", "", 200).Body.Bytes(), &rPage2)
	if len(rPage2.Comments) != 1 || rPage2.Comments[0].ID != reply2.ID || rPage2.Comments[0].ReplyTo != "carol" || rPage2.NextCursor != nil {
		t.Fatalf("回复第二页异常: %+v", rPage2)
	}
	req("GET", fmt.Sprintf("/comments/%d/replies", reply1.ID), "", "", 404)

	// 执行后台通知任务：验证评论与回复通知及幂等性
	settle()
	// 重放一次通知任务，确认不会重复生成
	if err := nSvc.RunComment(t.Context(), []byte(fmt.Sprintf(`{"comment":%d}`, reply1.ID))); err != nil {
		t.Fatal(err)
	}
	var aliceNotes, bobNotes, carolNotes notify.Page
	json.Unmarshal(req("GET", "/notifications", alice, "", 200).Body.Bytes(), &aliceNotes)
	json.Unmarshal(req("GET", "/notifications", bob, "", 200).Body.Bytes(), &bobNotes)
	json.Unmarshal(req("GET", "/notifications", carol, "", 200).Body.Bytes(), &carolNotes)
	// Alice 收到来自 Bob(root1)、Carol(reply1)、Dave(reply2) 的 3 条 comment 通知，不包含自己发的 root2
	if len(aliceNotes.Notifications) != 3 {
		t.Fatalf("alice 通知数 = %d, want 3 (%+v)", len(aliceNotes.Notifications), aliceNotes.Notifications)
	}
	// Bob 收到来自 Carol 的 1 条 reply 通知
	if len(bobNotes.Notifications) != 1 || bobNotes.Notifications[0].Kind != notify.Reply || bobNotes.Notifications[0].Actor != "carol" || bobNotes.Notifications[0].CommentBody != "agree!" {
		t.Fatalf("bob 通知异常: %+v", bobNotes.Notifications)
	}
	// Carol 收到来自 Dave 的 1 条 reply 通知
	if len(carolNotes.Notifications) != 1 || carolNotes.Notifications[0].Kind != notify.Reply || carolNotes.Notifications[0].Actor != "dave" {
		t.Fatalf("carol 通知异常: %+v", carolNotes.Notifications)
	}

	// 删除权限：Carol 不能删除 Dave 的回复（403）
	req("DELETE", fmt.Sprintf("/comments/%d", reply2.ID), carol, "", 403)
	// Dave 删除自己的回复：总评论数 4 -> 3，root1.reply_count 2 -> 1，Carol 的通知级联删除
	req("DELETE", fmt.Sprintf("/comments/%d", reply2.ID), dave, "", 204)
	json.Unmarshal(req("GET", fmt.Sprintf("/posts/%d", post1.ID), "", "", 200).Body.Bytes(), &detail)
	if detail.Comments != 3 {
		t.Fatalf("删除单条回复后 comments = %d, want 3", detail.Comments)
	}
	json.Unmarshal(req("GET", "/notifications", carol, "", 200).Body.Bytes(), &carolNotes)
	if len(carolNotes.Notifications) != 0 {
		t.Fatalf("删除回复后关联通知未级联清理: %+v", carolNotes.Notifications)
	}

	// 帖子作者 Alice 删除 Bob 的根评论 root1（含 1 条剩余回复 reply1）：
	// root1 与 reply1 一并删除，总评论数 3 -> 1（只剩 root2）
	req("DELETE", fmt.Sprintf("/comments/%d", root1.ID), alice, "", 204)
	json.Unmarshal(req("GET", fmt.Sprintf("/posts/%d", post1.ID), "", "", 200).Body.Bytes(), &detail)
	if detail.Comments != 1 {
		t.Fatalf("删除根评论后 comments = %d, want 1", detail.Comments)
	}
	var remaining comments.Page
	json.Unmarshal(req("GET", fmt.Sprintf("/posts/%d/comments", post1.ID), alice, "", 200).Body.Bytes(), &remaining)
	var ids []int64
	for _, c := range remaining.Comments {
		ids = append(ids, c.ID)
	}
	if !slices.Equal(ids, []int64{root2.ID}) {
		t.Fatalf("剩余评论 = %v, want [%d]", ids, root2.ID)
	}
	// 删除不存在的评论返回 404
	req("DELETE", fmt.Sprintf("/comments/%d", root1.ID), alice, "", 404)
}
