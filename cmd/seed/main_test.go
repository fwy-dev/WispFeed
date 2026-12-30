package main

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fwy-dev/WispFeed/internal/hot"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"gorm.io/gorm"
)

func TestRefuseBeforeConnecting(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://feed:feed@localhost:5432/feed")
	t.Setenv("BENCH_MARKER", "")
	for _, reset := range []string{"", "true", "feed", "feed_bench"} {
		err := run(t.Context(), 1000, 1, reset, false)
		if err == nil {
			t.Fatal("允许访问非压测连接")
		}
		if reset != "feed_bench" && err.Error() != "未明确确认重置 feed_bench，拒绝造数" {
			t.Fatal("缺少重置确认时应立即终止", err)
		}
	}
	if err := run(t.Context(), 1000, 1, "", true); err == nil {
		t.Fatal("--check 也不应允许访问非压测连接")
	}

	// 即使主库 DSN 满足格式，非隔离 Redis 或非隔离 MinIO 也必须在建连前被拒绝。
	validDSN := "postgres://bench_owner:" + strings.Repeat("b", 64) + "@bench-postgres:5432/feed_bench?sslmode=disable&connect_timeout=5"
	t.Setenv("DATABASE_URL", validDSN)
	t.Setenv("BENCH_MARKER", strings.Repeat("a", 64))
	t.Setenv("REDIS_URL", "redis://127.0.0.1:6379/0")
	if err := run(t.Context(), 1000, 1, "feed_bench", false); err == nil || !strings.Contains(err.Error(), "Redis") {
		t.Fatalf("应拒绝访问非隔离 Redis, got: %v", err)
	}
	t.Setenv("REDIS_URL", "redis://redis:6379/0")
	t.Setenv("MINIO_ENDPOINT", "http://127.0.0.1:9000")
	t.Setenv("MINIO_BUCKET", "feed-media")
	if err := run(t.Context(), 1000, 1, "feed_bench", false); err == nil || !strings.Contains(err.Error(), "对象存储") {
		t.Fatalf("应拒绝访问非隔离 MinIO, got: %v", err)
	}
}

func TestChineseCorpusAndTextStats(t *testing.T) {
	c1 := newCorpus(7)
	c2 := newCorpus(7)
	stats := newTextStats()

	var runeList []int
	var byteList []int
	for i := 1; i <= 500; i++ {
		role := RoleNormal
		if i <= 20 {
			role = RoleCelebrity
		} else if i <= 100 {
			role = RoleActive
		}
		bio1 := c1.Bio(int64(i), role, 0)
		bio2 := c2.Bio(int64(i), role, 0)
		if bio1 != bio2 {
			t.Fatalf("bio not reproducible at user %d: %q != %q", i, bio1, bio2)
		}
		if utf8.RuneCountInString(bio1) > maxBioRunes {
			t.Fatalf("bio too long: %d runes", utf8.RuneCountInString(bio1))
		}

		body1, topic1, tier1 := c1.Post(role)
		body2, topic2, tier2 := c2.Post(role)
		if body1 != body2 || topic1 != topic2 || tier1 != tier2 {
			t.Fatalf("post not reproducible at %d", i)
		}
		rc := utf8.RuneCountInString(body1)
		if rc < 1 || rc > maxPostRunes {
			t.Fatalf("post rune length out of bounds: %d", rc)
		}
		stats.Observe(body1, topic1, tier1)
		runeList = append(runeList, rc)
		byteList = append(byteList, len(body1))
	}

	slices.Sort(runeList)
	slices.Sort(byteList)
	snap := stats.Snapshot()

	if snap.Count != 500 {
		t.Fatalf("count=%d, want 500", snap.Count)
	}
	if snap.RunesMin != runeList[0] || snap.RunesMax != runeList[len(runeList)-1] {
		t.Fatalf("runes min/max mismatch: got %d/%d want %d/%d", snap.RunesMin, snap.RunesMax, runeList[0], runeList[len(runeList)-1])
	}
	if snap.RunesP50 != runeList[249] || snap.RunesP95 != runeList[474] {
		t.Fatalf("runes p50/p95 mismatch: got %d/%d want %d/%d", snap.RunesP50, snap.RunesP95, runeList[249], runeList[474])
	}
	if snap.BytesP50 != byteList[249] || snap.BytesP95 != byteList[474] {
		t.Fatalf("bytes p50/p95 mismatch: got %d/%d want %d/%d", snap.BytesP50, snap.BytesP95, byteList[249], byteList[474])
	}
	// 中文 UTF-8 平均每字符字节数应显著大于英文（约 2.6~3.0）。
	if snap.BytesPerRuneAvg < 2.2 {
		t.Fatalf("expected Chinese UTF-8 bytes/rune >= 2.2, got %.2f", snap.BytesPerRuneAvg)
	}
	for _, topic := range []Topic{TopicDaily, TopicTech, TopicCampus, TopicPhoto} {
		if snap.ByTopic[topic] == 0 {
			t.Fatalf("missing topic %s", topic)
		}
	}
	for _, tier := range []LengthTier{LenShort, LenMedium, LenLong} {
		if snap.ByLength[tier] == 0 {
			t.Fatalf("missing length tier %s", tier)
		}
	}

	cm := c1.Comment("user42")
	if !strings.Contains(cm, "@user42") || utf8.RuneCountInString(cm) > maxCommentRunes {
		t.Fatalf("unexpected comment: %q", cm)
	}
	rp := c1.Reply("user9")
	if !strings.Contains(rp, "@user9") || utf8.RuneCountInString(rp) > maxCommentRunes {
		t.Fatalf("unexpected reply: %q", rp)
	}
	s1, s2 := c1.StrangerMessage()
	if s1 == "" || s2 == "" {
		t.Fatal("empty stranger message")
	}
	if len(c1.MutualDialogue()) < 4 {
		t.Fatal("mutual dialogue too short")
	}
}

func TestResolveOptions(t *testing.T) {
	small, err := resolveOptions("small", 1000, 0, 1, "feed_bench", false, 0, 6, 2, false, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if small.Users != 1000 || small.BigThreshold != 80 {
		t.Fatalf("small preset mismatch: %+v", small)
	}

	medium, err := resolveOptions("medium", 1000, 0, 1, "feed_bench", false, 0, 6, 2, false, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if medium.Users != 10_000 || medium.BigThreshold != 200 {
		t.Fatalf("medium preset mismatch: %+v", medium)
	}

	large, err := resolveOptions("large", 1000, 0, 1, "feed_bench", false, 0, 6, 2, false, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if large.Users != 100_000 || large.BigThreshold != 1000 {
		t.Fatalf("large preset mismatch: %+v", large)
	}

	if _, err := resolveOptions("small", 500, 1, 1, "feed_bench", false, 0, 0, 0, true, false, ""); err == nil {
		t.Fatal("expected error for users < 1000")
	}
	if _, err := resolveOptions("large", 100_001, 1, 1, "feed_bench", false, 0, 0, 0, true, false, ""); err == nil {
		t.Fatal("expected error for users > 100000")
	}
	if _, err := resolveOptions("invalid", 1000, 0, 1, "feed_bench", false, 0, 0, 0, true, false, ""); err == nil {
		t.Fatal("expected error for invalid scale")
	}
}

func TestRenderCampusImage(t *testing.T) {
	for _, asPNG := range []bool{false, true} {
		data, err := renderCampusImage(2, asPNG)
		if err != nil {
			t.Fatalf("renderCampusImage(asPNG=%v): %v", asPNG, err)
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("DecodeConfig(asPNG=%v): %v", asPNG, err)
		}
		if cfg.Width != 640 || cfg.Height != 420 {
			t.Fatalf("unexpected image size %dx%d", cfg.Width, cfg.Height)
		}
		wantFmt := "jpeg"
		if asPNG {
			wantFmt = "png"
		}
		if format != wantFmt {
			t.Fatalf("format=%q want %q", format, wantFmt)
		}
	}
}

func TestSeedGraphOnLatestSchema(t *testing.T) {
	db := testdb.New(t)
	if err := db.Exec("insert into users(handle,password_hash,avatar_key) values ('old_user','!','avatars/1/old.jpg')").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("insert into media_staging(object_key) values ('derived/99/orphan.jpg')").Error; err != nil {
		t.Fatal(err)
	}

	opts, err := resolveOptions("small", 1000, 0, 1, "feed_bench", false, 0, 0, 0, true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	var res *seedResult
	if err := db.Transaction(func(tx *gorm.DB) error {
		var txErr error
		res, txErr = seedDatabase(tx, opts, "!")
		return txErr
	}); err != nil {
		t.Fatal(err)
	}

	var users, posts, jobs, stagingJobs, stagingLeft int
	if err := db.Raw(`select (select count(*) from users),(select count(*) from posts),
		(select count(*) from jobs where kind='media.remove' and payload->'keys'->>0='avatars/1/old.jpg'),
		(select count(*) from jobs where kind='media.remove' and payload->'keys'->>0='derived/99/orphan.jpg'),
		(select count(*) from media_staging)`).Row().Scan(&users, &posts, &jobs, &stagingJobs, &stagingLeft); err != nil {
		t.Fatal(err)
	}
	if users != 1000 || posts != 20000 || jobs != 1 || stagingJobs != 1 || stagingLeft != 0 {
		t.Fatalf("users=%d posts=%d cleanup=%d stagingJobs=%d stagingLeft=%d", users, posts, jobs, stagingJobs, stagingLeft)
	}

	// 1) 验证 handle 保持 user1..user1000 连续稳定，且有中文简介。
	var badHandles, chineseBios int
	if err := db.Raw(`select
		count(*) filter (where handle <> 'user' || id),
		count(*) filter (where octet_length(bio) > char_length(bio))
		from users`).Row().Scan(&badHandles, &chineseBios); err != nil {
		t.Fatal(err)
	}
	if badHandles != 0 || chineseBios < 700 {
		t.Fatalf("badHandles=%d chineseBios=%d", badHandles, chineseBios)
	}

	// 2) 验证 6 个大 V 路径测试账号严格关注 0/1/4/16/64/65 位大 V。
	if len(res.summary.ProbeUsers) != 6 {
		t.Fatalf("probe users count=%d", len(res.summary.ProbeUsers))
	}
	for i, want := range probeCelebrityCounts {
		p := res.summary.ProbeUsers[i]
		if p.ActualCelebrities != want || p.NormalFollowees != 10 {
			t.Fatalf("probe %s: actualCelebs=%d want=%d normal=%d", p.Handle, p.ActualCelebrities, want, p.NormalFollowees)
		}
	}

	// 3) 验证 followers_count、posts.likes_count、posts.comments_count、comments.reply_count 100% 精确一致。
	var mismatchedFollowers, mismatchedLikes, mismatchedComments, mismatchedReplies int
	if err := db.Raw(`
		select
			(select count(*) from users u where u.followers_count <> (select count(*) from follows f where f.followee_id = u.id)),
			(select count(*) from posts p where p.likes_count <> (select count(*) from likes l where l.post_id = p.id)),
			(select count(*) from posts p where p.comments_count <> (select count(*) from comments c where c.post_id = p.id)),
			(select count(*) from comments c where c.reply_count <> (select count(*) from comments r where r.root_id = c.id))
	`).Row().Scan(&mismatchedFollowers, &mismatchedLikes, &mismatchedComments, &mismatchedReplies); err != nil {
		t.Fatal(err)
	}
	if mismatchedFollowers != 0 || mismatchedLikes != 0 || mismatchedComments != 0 || mismatchedReplies != 0 {
		t.Fatalf("counter mismatch: followers=%d likes=%d comments=%d replies=%d",
			mismatchedFollowers, mismatchedLikes, mismatchedComments, mismatchedReplies)
	}

	// 4) 验证五类通知齐全、区分已读/未读，且 user1 有 >99 条未读通知。
	for _, kind := range []string{"like", "comment", "reply", "mention", "follow"} {
		if res.summary.Notifications.ByKind[kind] == 0 {
			t.Fatalf("missing notification kind %q", kind)
		}
	}
	if res.summary.Notifications.Read == 0 || res.summary.Notifications.Unread == 0 {
		t.Fatalf("expected both read and unread notifications: %+v", res.summary.Notifications)
	}
	var user1Unread int
	if err := db.Raw("select count(*) from notifications where user_id = 1 and read_at is null").Row().Scan(&user1Unread); err != nil {
		t.Fatal(err)
	}
	if user1Unread <= 99 {
		t.Fatalf("expected user1 unread > 99 for 99+ cap test, got %d", user1Unread)
	}

	// 5) 验证私信覆盖互关会话与陌生人消息，且所有非互关用户对每方向严格 <= 1 条消息。
	if res.summary.DirectMessages.MutualThreads == 0 || res.summary.DirectMessages.StrangerThreads == 0 {
		t.Fatalf("missing mutual or stranger DMs: %+v", res.summary.DirectMessages)
	}
	var strangerViolations int
	if err := db.Raw(`
		select count(*) from (
			select sender_id, recipient_id, count(*) as n
			from direct_messages dm
			where not (
				exists (select 1 from follows f1 where f1.follower_id = dm.sender_id and f1.followee_id = dm.recipient_id)
				and exists (select 1 from follows f2 where f2.follower_id = dm.recipient_id and f2.followee_id = dm.sender_id)
			)
			group by sender_id, recipient_id
			having count(*) > 1
		) violations`).Row().Scan(&strangerViolations); err != nil {
		t.Fatal(err)
	}
	if strangerViolations != 0 {
		t.Fatalf("found %d non-mutual DM directions exceeding 1-message limit", strangerViolations)
	}

	// 6) 验证帖子发布时间跨度覆盖新旧内容且单调非递减。
	var minTS, maxTS time.Time
	var outOfOrder int
	if err := db.Raw(`
		select min(created_at), max(created_at),
			(select count(*) from (
				select created_at, lag(created_at) over (order by id) as prev_at from posts
			) t where prev_at is not null and created_at < prev_at)
		from posts`).Row().Scan(&minTS, &maxTS, &outOfOrder); err != nil {
		t.Fatal(err)
	}
	if outOfOrder != 0 {
		t.Fatalf("posts created_at out of order: %d", outOfOrder)
	}
	if maxTS.Sub(minTS) < 80*24*time.Hour {
		t.Fatalf("expected post span >= 80 days, got %v", maxTS.Sub(minTS))
	}
}

func TestSeedReproducibility(t *testing.T) {
	db := testdb.New(t)
	opts, err := resolveOptions("small", 1000, 0, 42, "feed_bench", false, 0, 0, 0, true, false, "")
	if err != nil {
		t.Fatal(err)
	}

	fingerprint := func() string {
		var fp string
		err := db.Raw(`select md5(
			(select md5(string_agg(id || ':' || handle || ':' || bio, '|' order by id)) from users) ||
			(select md5(string_agg(follower_id || '>' || followee_id, ',' order by follower_id, followee_id)) from follows) ||
			(select md5(string_agg(id || ':' || user_id || ':' || body, '|' order by id)) from posts) ||
			(select md5(string_agg(post_id || ':' || user_id, ',' order by post_id, user_id)) from likes) ||
			(select md5(string_agg(id || ':' || post_id || ':' || body, '|' order by id)) from comments) ||
			(select md5(string_agg(id || ':' || sender_id || '>' || recipient_id || ':' || body, '|' order by id)) from direct_messages)
		)`).Row().Scan(&fp)
		if err != nil {
			t.Fatal(err)
		}
		return fp
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := seedDatabase(tx, opts, "!")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fp1 := fingerprint()

	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := seedDatabase(tx, opts, "!")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fp2 := fingerprint()

	if fp1 == "" || fp1 != fp2 {
		t.Fatalf("dataset not reproducible: %s != %s", fp1, fp2)
	}
}

func TestSeedRedisSeenAndHot(t *testing.T) {
	rdb := testdb.Redis(t)
	ctx := context.Background()
	// 预先写入陈旧的实体与主页缓存键，确认 seedRedis 按真实前缀清理干净。
	for _, stale := range []string{"post:entity:999", "user:brief:999", "user:profile:user999", "timeline:1"} {
		if err := rdb.Set(ctx, stale, "stale", time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
	}
	opts, err := resolveOptions("small", 1000, 0, 1, "feed_bench", false, 0, 0, 0, false, false, "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	fakeRes := &seedResult{
		hotPosts:     []postMeta{{id: 101}, {id: 102}, {id: 103}, {id: 104}, {id: 105}},
		recentPosts:  []postMeta{{id: 201}, {id: 202}, {id: 203}, {id: 204}, {id: 205}},
		probeUserIDs: []int64{995, 996, 997, 998, 999, 1000},
	}
	summary, err := seedRedis(ctx, rdb, opts, fakeRes, now)
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Enabled || summary.SeenUsers != 1000 || summary.SeenEntries == 0 || summary.HotPosts != 5 {
		t.Fatalf("unexpected redis summary: %+v", summary)
	}
	for _, stale := range []string{"post:entity:999", "user:brief:999", "user:profile:user999", "timeline:1"} {
		exists, err := rdb.Exists(ctx, stale).Result()
		if err != nil || exists != 0 {
			t.Fatalf("stale cache key %s was not cleaned (exists=%d err=%v)", stale, exists, err)
		}
	}
	n, err := rdb.ZCard(ctx, "seen:user:1").Result()
	if err != nil || n == 0 {
		t.Fatalf("seen:user:1 zcard=%d err=%v", n, err)
	}
	store := hot.NewStore(rdb)
	entries, _, ok := store.SnapshotPage(ctx, now, 0, 10)
	if !ok || len(entries) != 5 || entries[0].PostID != 101 {
		t.Fatalf("hot snapshot ok=%v entries=%+v", ok, entries)
	}
}

func TestSkipRedisStillInvalidatesPreviousDataset(t *testing.T) {
	ctx := t.Context()
	rdb := testdb.Redis(t)
	keys := []string{"timeline:2", "author:posts:3", "post:entity:13", "user:brief:2", "user:profile:user2", "seen:user:2", "hot:post:merge:1m:1"}
	for _, key := range append(keys, "unrelated") {
		if err := rdb.Set(ctx, key, "old", time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
	}
	got, err := seedRedis(ctx, rdb, Options{SkipRedis: true}, nil, time.Now())
	if err != nil || got.Enabled {
		t.Fatalf("预热状态异常: %+v %v", got, err)
	}
	if n, err := rdb.Exists(ctx, keys...).Result(); err != nil || n != 0 {
		t.Fatalf("有 %d 个旧缓存残留: %v", n, err)
	}
	if err := rdb.Get(ctx, "unrelated").Err(); err != nil {
		t.Fatal("误删无关键", err)
	}
}
