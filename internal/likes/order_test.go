package likes_test

import (
	"testing"

	"github.com/fwy-dev/WispFeed/internal/likes"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
)

func TestOrderedLikeEventsIdempotencyAndOutOfOrderGovernance(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	if err := db.Exec(`insert into users (handle, password_hash) values ('alice','!'), ('bob','!')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`insert into posts (user_id, body) values (1, 'ordered post')`).Error; err != nil {
		t.Fatal(err)
	}

	// 1) 乱序场景：取消赞（seq=2）先于点赞（seq=1）到达
	applied, err := likes.ApplyOrderedEvent(ctx, db, likes.OrderedEvent{
		EventID: "like-evt-2", UserID: 2, PostID: 1, Liked: false, Seq: 2,
	})
	if err != nil || !applied {
		t.Fatalf("seq=2 unlike failed: applied=%v err=%v", applied, err)
	}
	// 迟到的 seq=1 点赞事件到达，必须被 CAS 条件（seq < excluded.seq）丢弃，不能错误翻转为已点赞
	applied, err = likes.ApplyOrderedEvent(ctx, db, likes.OrderedEvent{
		EventID: "like-evt-1", UserID: 2, PostID: 1, Liked: true, Seq: 1,
	})
	if err != nil || applied {
		t.Fatalf("stale seq=1 should be dropped: applied=%v err=%v", applied, err)
	}

	var count int64
	if err := db.Table("likes").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("out-of-order stale like leaked into likes table: count=%d err=%v", count, err)
	}

	// 2) 新版本号 seq=3 点赞生效，重复投递同一 event_id 幂等忽略
	applied, err = likes.ApplyOrderedEvent(ctx, db, likes.OrderedEvent{
		EventID: "like-evt-3", UserID: 2, PostID: 1, Liked: true, Seq: 3,
	})
	if err != nil || !applied {
		t.Fatalf("seq=3 like failed: applied=%v err=%v", applied, err)
	}
	applied, err = likes.ApplyOrderedEvent(ctx, db, likes.OrderedEvent{
		EventID: "like-evt-3", UserID: 2, PostID: 1, Liked: true, Seq: 3,
	})
	if err != nil || applied {
		t.Fatalf("duplicate seq=3 should be ignored: applied=%v err=%v", applied, err)
	}

	// 折叠计数后精确收敛为 1
	if _, err := likes.NewRepository(db).Fold(ctx); err != nil {
		t.Fatal(err)
	}
	var likesCount int
	if err := db.Raw("select likes_count from posts where id = 1").Row().Scan(&likesCount); err != nil || likesCount != 1 {
		t.Fatalf("expected likes_count=1 after ordered events, got %d (%v)", likesCount, err)
	}
}
