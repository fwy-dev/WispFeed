package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"gorm.io/gorm"
)

const unnestBatchSize = 5000

type userPair struct {
	a, b int64
}

type postMeta struct {
	id        int64
	authorID  int64
	createdAt time.Time
}

type rootCommentMeta struct {
	id            int64
	postID        int64
	postAuthorID  int64
	authorID      int64
	createdAt     time.Time
	mentionUserID int64
}

type replyCommentMeta struct {
	id            int64
	postID        int64
	postAuthorID  int64
	authorID      int64
	replyToUserID int64
	createdAt     time.Time
	mentionUserID int64
}

type notifRow struct {
	userID       int64
	kind         string
	actorID      int64
	postID       *int64
	commentID    *int64
	actorCount   int32
	recentActors string
	createdAt    time.Time
	readAt       *time.Time
}

type likeActorRow struct {
	postID    int64
	actorID   int64
	createdAt time.Time
}

type dmRow struct {
	senderID    int64
	recipientID int64
	clientID    string
	body        string
	createdAt   time.Time
	readAt      *time.Time
}

// seedResult 返回写入数据库后的中间上下文，供 Redis 与真实媒体步骤复用。
type seedResult struct {
	summary          Summary
	hotPosts         []postMeta
	recentPosts      []postMeta
	celebIDs         []int64
	probeUserIDs     []int64
	activeUserCount  int
	normalUserOffset int
}

// seedGraph 是向后兼容的入口（便于既有测试与单测直接调用）。
func seedGraph(tx *gorm.DB, users int, seed uint64, hash string) error {
	opts, err := resolveOptions("", users, 1, seed, "", false, 0, 0, 0, true, false, "")
	if err != nil {
		return err
	}
	_, err = seedDatabase(tx, opts, hash)
	return err
}

func seedDatabase(tx *gorm.DB, opts Options, hash string) (*seedResult, error) {
	totalStart := time.Now()

	// TRUNCATE 不触发行级删除钩子，重置数据之前先交接文件清单（含暂存派生文件）并保留已有回收任务。
	if err := tx.Exec("lock table users, post_media, media_uploads, media_staging in access exclusive mode").Error; err != nil {
		return nil, err
	}
	// 尚在上传的对象需要凭上传 ID 中止。保留记录，避免重置后留下无法追踪的残片。
	var uploading bool
	if err := tx.Raw("select exists(select 1 from media_uploads where status='uploading')").Row().Scan(&uploading); err != nil {
		return nil, err
	}
	if uploading {
		return nil, errors.New("finish or abort active uploads before resetting the dataset")
	}
	if err := tx.Exec("delete from jobs where kind <> 'media.remove'").Error; err != nil {
		return nil, err
	}
	if err := tx.Exec(`insert into jobs(kind,payload)
 select 'media.remove',jsonb_build_object('keys',array_remove(array[object_key,cover_key,playback_key],null))
 from post_media
 union all
 select 'media.remove',jsonb_build_object('keys',array[avatar_key])
 from users where avatar_key is not null and avatar_key<>''
 union all
 select 'media.remove',jsonb_build_object('keys',array[object_key])
 from media_staging where object_key is not null and object_key<>''`).Error; err != nil {
		return nil, err
	}
	// 清空数据并重置序列，首个用户 ID 固定为 1。
	if err := tx.Exec(`
		truncate users, direct_messages, user_sessions, posts, post_media, media_staging, media_uploads, media_upload_parts,
			comments, follows, likes, like_deltas, like_op_state, notifications, notification_like_actors, mq_processed_events
		restart identity`).Error; err != nil {
		return nil, err
	}
	// 只写入本次生成的 ID，配置仅在造数事务内生效。
	if err := tx.Exec("set local session_replication_role = replica").Error; err != nil {
		return nil, err
	}

	users := opts.Users
	anchor := opts.AnchorTime
	if anchor.IsZero() {
		anchor = DefaultAnchorTime
	}

	// 划分用户角色区间：大 V 池、活跃用户、普通用户、以及末尾 6 个大 V 查询路径测试账号。
	probeCount := len(probeCelebrityCounts)
	probeStart := users - probeCount + 1
	regularUsers := probeStart - 1

	celebPool := max(70, users/500)
	if celebPool > regularUsers/4 {
		celebPool = regularUsers / 4
	}
	activeCount := (regularUsers - celebPool) * 15 / 100
	if activeCount < 30 {
		activeCount = min(30, regularUsers-celebPool)
	}
	activeEnd := celebPool + activeCount

	roleOf := func(uid int64) (UserRole, int) {
		switch {
		case uid >= int64(probeStart):
			return RoleProbe, probeCelebrityCounts[int(uid)-probeStart]
		case uid <= int64(celebPool):
			return RoleCelebrity, 0
		case uid <= int64(activeEnd):
			return RoleActive, 0
		default:
			return RoleNormal, 0
		}
	}

	corpus := newCorpus(opts.Seed)
	textStats := newTextStats()

	// 1. 写入 users（保留 user1..userN 稳定 handle，中文昵称与简介写入 bio）。
	if err := insertUsers(tx, users, hash, anchor, roleOf, corpus); err != nil {
		return nil, err
	}

	// 2. 写入 follows（保留 20% Zipf + 80% 均匀机制，补足 65 位大 V 达标，并构造 6 个路径测试账号）。
	followInfo, err := insertFollows(tx, opts, regularUsers, celebPool, activeEnd, probeStart, anchor)
	if err != nil {
		return nil, err
	}

	// 按刚写入的关注关系精确更新粉丝数。
	if err := tx.Exec(`
		update users u
		set followers_count = c.n
		from (select followee_id, count(*) as n from follows group by followee_id) c
		where u.id = c.followee_id`).Error; err != nil {
		return nil, err
	}

	// 校验 6 个大 V 查询路径测试账号的真实数据库关注大 V 数。
	probeSummaries, err := verifyProbeUsers(tx, probeStart, opts.BigThreshold)
	if err != nil {
		return nil, err
	}

	// 统计真实达到大 V 阈值的账号总数。
	var actualCelebs int
	if err := tx.Raw("select count(*) from users where followers_count >= ?", opts.BigThreshold).Row().Scan(&actualCelebs); err != nil {
		return nil, err
	}

	// 3. 写入中文帖子（四主题 × 短/中/长分层 × 90 天新旧分段时间戳）。
	postInfo, err := insertPosts(tx, opts, regularUsers, celebPool, activeEnd, followInfo.probeNormals, anchor, roleOf, corpus, textStats)
	if err != nil {
		return nil, err
	}

	// 4. 写入偏斜分布的点赞并回填 posts.likes_count。
	likeInfo, err := insertLikes(tx, opts, regularUsers, postInfo.hotPosts, postInfo.normalPosts, anchor)
	if err != nil {
		return nil, err
	}
	if err := tx.Exec(`
		update posts p
		set likes_count = c.n
		from (select post_id, count(*) as n from likes group by post_id) c
		where p.id = c.post_id`).Error; err != nil {
		return nil, err
	}

	// 5. 写入偏斜分布的中文根评论、二级回复与 @提及，并回填 reply_count 与 comments_count。
	commentInfo, err := insertComments(tx, opts, regularUsers, postInfo.hotPosts, postInfo.normalPosts, anchor, corpus)
	if err != nil {
		return nil, err
	}
	if err := tx.Exec(`
		update comments c
		set reply_count = r.n
		from (select root_id, count(*) as n from comments where root_id is not null group by root_id) r
		where c.id = r.root_id`).Error; err != nil {
		return nil, err
	}
	if err := tx.Exec(`
		update posts p
		set comments_count = c.n
		from (select post_id, count(*) as n from comments group by post_id) c
		where p.id = c.post_id`).Error; err != nil {
		return nil, err
	}

	// 6. 写入五类已读与未读通知（含点赞折叠聚合与 notification_like_actors），回填 seen_notification。
	notifSummary, err := insertNotifications(tx, opts, followInfo, likeInfo, commentInfo, anchor)
	if err != nil {
		return nil, err
	}
	if err := tx.Exec(`
		update users u
		set seen_notification = c.max_id
		from (select user_id, max(id) as max_id from notifications where read_at is not null group by user_id) c
		where u.id = c.user_id`).Error; err != nil {
		return nil, err
	}

	// 7. 写入互关多轮私信会话与非互关陌生人单条消息。
	dmSummary, err := insertDirectMessages(tx, opts, followInfo, anchor, corpus)
	if err != nil {
		return nil, err
	}

	probeIDs := make([]int64, len(probeSummaries))
	for i, p := range probeSummaries {
		probeIDs[i] = p.UserID
	}
	celebIDs := make([]int64, 65)
	for i := range celebIDs {
		celebIDs[i] = int64(i + 1)
	}

	normalCount := regularUsers - celebPool - activeCount
	summary := Summary{
		Scale:            opts.Scale,
		Seed:             opts.Seed,
		Users:            users,
		BigThreshold:     opts.BigThreshold,
		CelebritiesCount: actualCelebs,
		ActiveUsersCount: activeCount,
		NormalUsersCount: normalCount,
		Follows:          followInfo.totalFollows,
		BasePosts:        postInfo.totalPosts,
		TotalPosts:       postInfo.totalPosts,
		Likes:            likeInfo.totalLikes,
		HotPostsCount:    len(postInfo.hotPosts),
		TopPostLikes:     likeInfo.topPostLikes,
		Comments:         commentInfo.rootCount + commentInfo.replyCount,
		RootComments:     commentInfo.rootCount,
		ReplyComments:    commentInfo.replyCount,
		MentionComments:  commentInfo.mentionCount,
		Notifications:    notifSummary,
		DirectMessages:   dmSummary,
		PostText:         textStats.Snapshot(),
		ProbeUsers:       probeSummaries,
		ElapsedSeconds:   time.Since(totalStart).Seconds(),
		AnchorTime:       anchor,
	}

	return &seedResult{
		summary:          summary,
		hotPosts:         postInfo.hotPosts,
		recentPosts:      postInfo.recentPosts,
		celebIDs:         celebIDs,
		probeUserIDs:     probeIDs,
		activeUserCount:  activeCount,
		normalUserOffset: activeEnd + 1,
	}, nil
}

// ---------------------------------------------------------------------------
// 1. Users
// ---------------------------------------------------------------------------

func insertUsers(
	tx *gorm.DB,
	users int,
	hash string,
	anchor time.Time,
	roleOf func(int64) (UserRole, int),
	corpus *Corpus,
) error {
	start := time.Now()
	handles := make([]string, 0, unnestBatchSize)
	hashes := make([]string, 0, unnestBatchSize)
	bios := make([]string, 0, unnestBatchSize)
	createdAts := make([]time.Time, 0, unnestBatchSize)

	flush := func() error {
		if len(handles) == 0 {
			return nil
		}
		err := tx.Exec(`
			insert into users (handle, password_hash, bio, created_at)
			select * from unnest($1::text[], $2::text[], $3::text[], $4::timestamptz[])`,
			handles, hashes, bios, createdAts).Error
		handles, hashes, bios, createdAts = handles[:0], hashes[:0], bios[:0], createdAts[:0]
		return err
	}

	span := 360 * 24 * time.Hour
	oldest := anchor.Add(-span)
	for i := 1; i <= users; i++ {
		uid := int64(i)
		role, probeCelebs := roleOf(uid)
		handles = append(handles, fmt.Sprintf("user%d", i))
		hashes = append(hashes, hash)
		bios = append(bios, corpus.Bio(uid, role, probeCelebs))
		// 越早的账号大体注册越早，保留 90 天以上老用户与近几天新用户。
		offset := time.Duration(float64(span) * float64(i-1) / float64(max(1, users-1)))
		createdAts = append(createdAts, oldest.Add(offset))
		if len(handles) == unnestBatchSize {
			if err := flush(); err != nil {
				return fmt.Errorf("insert users: %w", err)
			}
		}
	}
	if err := flush(); err != nil {
		return fmt.Errorf("insert users: %w", err)
	}
	fmt.Printf("%-14s %9d rows  %5.1fs\n", "users", users, time.Since(start).Seconds())
	return nil
}

// ---------------------------------------------------------------------------
// 2. Follows（保留 Zipf + 均匀分布，补齐 65 位大 V，构造 6 个路径探针账号）
// ---------------------------------------------------------------------------

type followResult struct {
	totalFollows  int64
	probeNormals  []int64
	mutualPairs   []userPair
	strangerPairs []userPair
	followSamples []userPair // (follower, followee) 用于生成关注通知
}

func insertFollows(
	tx *gorm.DB,
	opts Options,
	regularUsers, celebPool, activeEnd, probeStart int,
	anchor time.Time,
) (*followResult, error) {
	start := time.Now()
	r := rand.New(rand.NewPCG(opts.Seed, 0))
	big := rand.NewZipf(r, 1.2, 5, uint64(regularUsers-1))
	pick := func() int64 {
		if r.IntN(5) == 0 {
			return int64(big.Uint64()) + 1
		}
		return r.Int64N(int64(regularUsers)) + 1
	}

	const trackedCelebs = 65
	wordsPerCeleb := (regularUsers + 63) / 64
	celebBits := make([]uint64, (trackedCelebs+1)*wordsPerCeleb)
	setCelebBit := func(celeb, follower int64) {
		if celeb < 1 || celeb > trackedCelebs || follower < 1 || int(follower) > regularUsers {
			return
		}
		idx := int(celeb)*wordsPerCeleb + int(follower-1)/64
		celebBits[idx] |= 1 << uint((follower-1)%64)
	}
	hasCelebBit := func(celeb, follower int64) bool {
		if celeb < 1 || celeb > trackedCelebs || follower < 1 || int(follower) > regularUsers {
			return false
		}
		idx := int(celeb)*wordsPerCeleb + int(follower-1)/64
		return (celebBits[idx] & (1 << uint((follower-1)%64))) != 0
	}

	followerCounts := make([]int32, opts.Users+1)

	// 记录小窗口内关注边用于精确识别互关对与非互关陌生人对。
	edgeWindow := min(regularUsers, 800)
	windowEdges := make(map[int64]struct{}, edgeWindow*40)
	edgeKey := func(a, b int64) int64 { return (a << 32) | b }

	followers := make([]int64, 0, unnestBatchSize)
	followees := make([]int64, 0, unnestBatchSize)
	createdAts := make([]time.Time, 0, unnestBatchSize)
	var total int64

	flush := func() error {
		if len(followers) == 0 {
			return nil
		}
		err := tx.Exec(`
			insert into follows (follower_id, followee_id, created_at)
			select * from unnest($1::bigint[], $2::bigint[], $3::timestamptz[])`,
			followers, followees, createdAts).Error
		followers, followees, createdAts = followers[:0], followees[:0], createdAts[:0]
		return err
	}

	followStart := anchor.Add(-120 * 24 * time.Hour)
	followSpan := 119 * 24 * time.Hour
	addEdge := func(follower, followee int64, ts time.Time) error {
		followers = append(followers, follower)
		followees = append(followees, followee)
		createdAts = append(createdAts, ts)
		followerCounts[followee]++
		setCelebBit(followee, follower)
		if int(follower) <= edgeWindow && int(followee) <= edgeWindow {
			windowEdges[edgeKey(follower, followee)] = struct{}{}
		}
		total++
		if len(followers) == unnestBatchSize {
			return flush()
		}
		return nil
	}

	followSamples := make([]userPair, 0, min(opts.Users/2, 20_000))
	sampleCap := cap(followSamples)
	// 先确保 user1/user2/user3 互关（使用有序切片，避免 map 遍历引入非确定性）。
	preseeded := map[int64][]int64{
		1: {2, 3},
		2: {1, 3},
		3: {1, 2},
	}

	seen := make(map[int64]bool, 256)
	for follower := int64(1); follower <= int64(regularUsers); follower++ {
		clear(seen)
		target := 10 + int(190*math.Pow(r.Float64(), 4))
		if pre, ok := preseeded[follower]; ok {
			for _, id := range pre {
				seen[id] = true
				ts := followStart.Add(time.Duration(r.Int64N(int64(followSpan))))
				if err := addEdge(follower, id, ts); err != nil {
					return nil, fmt.Errorf("insert follows: %w", err)
				}
				if target > 0 {
					target--
				}
			}
		}
		for target > 0 {
			id := pick()
			if id == follower || seen[id] {
				continue
			}
			seen[id] = true
			target--
			ts := followStart.Add(time.Duration(r.Int64N(int64(followSpan))))
			if err := addEdge(follower, id, ts); err != nil {
				return nil, fmt.Errorf("insert follows: %w", err)
			}
			// 优先收集指向头部账号的关注样本。
			if len(followSamples) < sampleCap && (id <= 20 || r.IntN(30) == 0) {
				followSamples = append(followSamples, userPair{follower, id})
			}
		}
	}

	// 补足前 65 位大 V 的粉丝数达到 bigThreshold（小/中规模及尾部大 V 均确保达标）。
	for c := int64(1); c <= trackedCelebs; c++ {
		need := opts.BigThreshold - int(followerCounts[c])
		if need <= 0 {
			continue
		}
		// 确定性步进选取未关注该大 V 的普通用户补齐，避免重复主键。
		step := int64(7919)
		for int64(regularUsers)%step == 0 {
			step += 2
		}
		cur := (c*1013 + int64(opts.Seed)*37) % int64(regularUsers)
		checked := 0
		for need > 0 && checked < regularUsers {
			checked++
			cur = (cur + step) % int64(regularUsers)
			u := cur + 1
			if u == c || hasCelebBit(c, u) {
				continue
			}
			ts := followStart.Add(time.Duration(r.Int64N(int64(followSpan))))
			if err := addEdge(u, c, ts); err != nil {
				return nil, fmt.Errorf("insert celeb follows: %w", err)
			}
			if len(followSamples) < sampleCap && c <= 20 {
				followSamples = append(followSamples, userPair{u, c})
			}
			need--
		}
		if need > 0 {
			return nil, fmt.Errorf("unable to reach big-threshold %d for celebrity user%d", opts.BigThreshold, c)
		}
	}

	// 选出 10 位粉丝数严格低于 bigThreshold - len(probeCelebrityCounts) - 2 的普通活跃作者。
	maxNormalFollowers := int32(opts.BigThreshold - len(probeCelebrityCounts) - 2)
	probeNormals := make([]int64, 0, 10)
	for u := int64(celebPool + 1); u <= int64(regularUsers) && len(probeNormals) < 10; u++ {
		if followerCounts[u] <= maxNormalFollowers {
			probeNormals = append(probeNormals, u)
		}
	}
	if len(probeNormals) < 10 {
		for u := int64(regularUsers); u > trackedCelebs && len(probeNormals) < 10; u-- {
			if followerCounts[u] <= maxNormalFollowers && !slices.Contains(probeNormals, u) {
				probeNormals = append(probeNormals, u)
			}
		}
	}
	if len(probeNormals) == 0 {
		return nil, errors.New("could not find normal followees below big-threshold for probe users")
	}

	// 从窗口边集合提取互关对（先全量提取再排序截断，保证 100% 确定性）。
	maxPairs := max(80, min(opts.Users/4, 4000))
	mutualPairs := make([]userPair, 0, maxPairs)
	// 先放入 user1/user2/user3 的确定性互关对。
	mutualPairs = append(mutualPairs, userPair{1, 2}, userPair{1, 3}, userPair{2, 3})
	seenMutual := map[int64]bool{edgeKey(1, 2): true, edgeKey(1, 3): true, edgeKey(2, 3): true}

	for k := range windowEdges {
		a := k >> 32
		b := k & 0xffffffff
		if a >= b {
			continue
		}
		if _, ok := windowEdges[edgeKey(b, a)]; ok && !seenMutual[edgeKey(a, b)] {
			seenMutual[edgeKey(a, b)] = true
			mutualPairs = append(mutualPairs, userPair{a, b})
		}
	}
	slices.SortFunc(mutualPairs, func(x, y userPair) int {
		if c := cmp.Compare(x.a, y.a); c != 0 {
			return c
		}
		return cmp.Compare(x.b, y.b)
	})

	// 中/大规模下窗口内自然互关对较稀疏；在安全活跃区补充适量真实互关边（远离 bigThreshold 且避开 probeNormals）。
	desiredMutualPairs := min(maxPairs, max(40, opts.Users/28))
	if len(mutualPairs) < desiredMutualPairs {
		safeCap := int32(opts.BigThreshold - len(probeCelebrityCounts) - 4)
		pairCandidates := make([]int64, 0, (desiredMutualPairs-len(mutualPairs))*2)
		for u := int64(celebPool + 1); u <= int64(regularUsers) && len(pairCandidates) < (desiredMutualPairs-len(mutualPairs))*2; u++ {
			if followerCounts[u] < safeCap && !slices.Contains(probeNormals, u) {
				pairCandidates = append(pairCandidates, u)
			}
		}
		for i := 0; i+1 < len(pairCandidates) && len(mutualPairs) < desiredMutualPairs; i += 2 {
			a, b := pairCandidates[i], pairCandidates[i+1]
			if seenMutual[edgeKey(a, b)] {
				continue
			}
			// 仅当两人尚未在窗口边中存在单向或双向关系时写入，避免主键冲突（超出 edgeWindow 时用 on conflict do nothing 兜底）。
			_, hasAB := windowEdges[edgeKey(a, b)]
			_, hasBA := windowEdges[edgeKey(b, a)]
			if int(a) > edgeWindow || int(b) > edgeWindow {
				// 先 flush 之前批量边，再安全补入双向互关边。
				if err := flush(); err != nil {
					return nil, fmt.Errorf("flush before mutual pair: %w", err)
				}
				ts := anchor.Add(-time.Duration(10+(i%40)) * 24 * time.Hour)
				resInsert := tx.Exec(`
					insert into follows (follower_id, followee_id, created_at)
					values (?, ?, ?), (?, ?, ?)
					on conflict do nothing`, a, b, ts, b, a, ts)
				if resInsert.Error != nil {
					return nil, fmt.Errorf("insert mutual pair: %w", resInsert.Error)
				}
				total += resInsert.RowsAffected
				followerCounts[a]++
				followerCounts[b]++
			} else {
				ts := anchor.Add(-time.Duration(10+(i%40)) * 24 * time.Hour)
				if !hasAB {
					if err := addEdge(a, b, ts); err != nil {
						return nil, fmt.Errorf("insert mutual edge ab: %w", err)
					}
				}
				if !hasBA {
					if err := addEdge(b, a, ts); err != nil {
						return nil, fmt.Errorf("insert mutual edge ba: %w", err)
					}
				}
			}
			seenMutual[edgeKey(a, b)] = true
			mutualPairs = append(mutualPairs, userPair{a, b})
		}
	}
	if len(mutualPairs) > maxPairs {
		mutualPairs = mutualPairs[:maxPairs]
	}

	// 为 6 个路径测试账号精确写入 0、1、4、16、64、65 个大 V 与 10 个普通活跃作者。
	for idx, celebTarget := range probeCelebrityCounts {
		probeUID := int64(probeStart + idx)
		for c := int64(1); c <= int64(celebTarget); c++ {
			ts := anchor.Add(-time.Duration(30-idx) * 24 * time.Hour)
			if err := addEdge(probeUID, c, ts); err != nil {
				return nil, fmt.Errorf("insert probe celeb follows: %w", err)
			}
		}
		for _, normalID := range probeNormals {
			ts := anchor.Add(-time.Duration(20-idx) * 24 * time.Hour)
			if err := addEdge(probeUID, normalID, ts); err != nil {
				return nil, fmt.Errorf("insert probe normal follows: %w", err)
			}
		}
	}

	if err := flush(); err != nil {
		return nil, fmt.Errorf("insert follows flush: %w", err)
	}

	// 保障 user1 有充足的关注通知样本（>= 130 条）以覆盖 99+ 未读封顶场景（完全确定性扫描位图）。
	user1Samples := make([]userPair, 0, 140)
	for u := int64(2); u <= int64(regularUsers) && len(user1Samples) < 140; u++ {
		if hasCelebBit(1, u) {
			user1Samples = append(user1Samples, userPair{u, 1})
		}
	}
	followSamples = append(user1Samples, followSamples...)

	strangerPairs := make([]userPair, 0, maxPairs)
	// 先安排若干发给 user1 和 user2 的陌生人消息，方便登录体验。
	for candidate := int64(4); candidate <= int64(edgeWindow) && len(strangerPairs) < 6; candidate++ {
		_, ab := windowEdges[edgeKey(candidate, 1)]
		_, ba := windowEdges[edgeKey(1, candidate)]
		if !(ab && ba) {
			strangerPairs = append(strangerPairs, userPair{candidate, 1})
		}
	}
	for candidate := int64(4); candidate <= int64(edgeWindow) && len(strangerPairs) < 12; candidate++ {
		_, ab := windowEdges[edgeKey(candidate, 2)]
		_, ba := windowEdges[edgeKey(2, candidate)]
		if !(ab && ba) {
			strangerPairs = append(strangerPairs, userPair{candidate, 2})
		}
	}
	seenStranger := make(map[int64]bool, maxPairs)
	for _, p := range strangerPairs {
		seenStranger[edgeKey(p.a, p.b)] = true
	}
	for tries := 0; len(strangerPairs) < maxPairs && tries < maxPairs*8; tries++ {
		a := int64(1 + r.IntN(edgeWindow))
		b := int64(1 + r.IntN(edgeWindow))
		if a == b || seenStranger[edgeKey(a, b)] || seenStranger[edgeKey(b, a)] {
			continue
		}
		_, ab := windowEdges[edgeKey(a, b)]
		_, ba := windowEdges[edgeKey(b, a)]
		if ab && ba {
			continue // 互关对不作为陌生人消息样本
		}
		seenStranger[edgeKey(a, b)] = true
		strangerPairs = append(strangerPairs, userPair{a, b})
	}

	fmt.Printf("%-14s %9d rows  %5.1fs\n", "follows", total, time.Since(start).Seconds())
	return &followResult{
		totalFollows:  total,
		probeNormals:  probeNormals,
		mutualPairs:   mutualPairs,
		strangerPairs: strangerPairs,
		followSamples: followSamples,
	}, nil
}

func verifyProbeUsers(tx *gorm.DB, probeStart, bigThreshold int) ([]ProbeUserSummary, error) {
	out := make([]ProbeUserSummary, len(probeCelebrityCounts))
	for i, target := range probeCelebrityCounts {
		uid := int64(probeStart + i)
		var actualCelebs, totalFollows int
		err := tx.Raw(`
			select
				count(*) filter (where u.followers_count >= ?) as celebs,
				count(*) as total
			from follows f
			join users u on u.id = f.followee_id
			where f.follower_id = ?`, bigThreshold, uid).Row().Scan(&actualCelebs, &totalFollows)
		if err != nil {
			return nil, fmt.Errorf("verify probe user%d: %w", uid, err)
		}
		if actualCelebs != target {
			return nil, fmt.Errorf("probe user%d follows %d celebrities (>=%d followers), want %d",
				uid, actualCelebs, bigThreshold, target)
		}
		out[i] = ProbeUserSummary{
			UserID:            uid,
			Handle:            fmt.Sprintf("user%d", uid),
			TargetCelebrities: target,
			ActualCelebrities: actualCelebs,
			NormalFollowees:   totalFollows - actualCelebs,
			TotalFollowees:    totalFollows,
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 3. Posts（中文四主题 × 短中长 × 90 天新旧分段）
// ---------------------------------------------------------------------------

type postResult struct {
	totalPosts  int64
	hotPosts    []postMeta
	normalPosts []postMeta
	recentPosts []postMeta
}

func postTimestamp(idx, total int64, anchor time.Time) time.Time {
	if total <= 1 {
		return anchor
	}
	// 按四段密度映射，保证 id 递增时 created_at 严格单调非递减且覆盖新旧不同时间段。
	p := float64(idx) / float64(total-1)
	var offset time.Duration
	switch {
	case p < 0.30:
		// 旧内容：90 天前 -> 30 天前
		f := p / 0.30
		offset = -90*24*time.Hour + time.Duration(f*float64(60*24*time.Hour))
	case p < 0.70:
		// 中期内容：30 天前 -> 7 天前
		f := (p - 0.30) / 0.40
		offset = -30*24*time.Hour + time.Duration(f*float64(23*24*time.Hour))
	case p < 0.95:
		// 近期内容：7 天前 -> 24 小时前
		f := (p - 0.70) / 0.25
		offset = -7*24*time.Hour + time.Duration(f*float64(6*24*time.Hour))
	default:
		// 最新内容：24 小时前 -> anchor
		f := (p - 0.95) / 0.05
		offset = -24*time.Hour + time.Duration(f*float64(24*time.Hour))
	}
	return anchor.Add(offset).Truncate(time.Microsecond)
}

func insertPosts(
	tx *gorm.DB,
	opts Options,
	regularUsers, celebPool, activeEnd int,
	probeNormals []int64,
	anchor time.Time,
	roleOf func(int64) (UserRole, int),
	corpus *Corpus,
	stats *TextStats,
) (*postResult, error) {
	start := time.Now()
	totalPosts := int64(20 * opts.Users)
	r := rand.New(rand.NewPCG(opts.Seed, 2))
	big := rand.NewZipf(r, 1.2, 5, uint64(regularUsers-1))

	// 保障前 65 位大 V 与 10 位探针普通作者在整条时间线上均有充足发帖。
	guaranteedAuthors := make([]int64, 0, 65+len(probeNormals))
	for c := int64(1); c <= 65; c++ {
		guaranteedAuthors = append(guaranteedAuthors, c)
	}
	guaranteedAuthors = append(guaranteedAuthors, probeNormals...)
	guaranteedRounds := 30
	guaranteedTotal := int64(len(guaranteedAuthors) * guaranteedRounds)
	guaranteedStride := max(int64(1), totalPosts/max(int64(1), guaranteedTotal))
	guaranteedCursor := int64(0)

	pickAuthor := func(i int64) int64 {
		if guaranteedCursor < guaranteedTotal && i%guaranteedStride == 0 {
			uid := guaranteedAuthors[guaranteedCursor%int64(len(guaranteedAuthors))]
			guaranteedCursor++
			return uid
		}
		v := r.IntN(100)
		switch {
		case v < 20:
			return int64(big.Uint64()) + 1
		case v < 55 && activeEnd > celebPool:
			// 活跃用户发帖频次高于普通用户
			return int64(celebPool) + 1 + r.Int64N(int64(activeEnd-celebPool))
		default:
			return r.Int64N(int64(regularUsers)) + 1
		}
	}

	hotCap := min(int(totalPosts), max(80, opts.Users/20))
	normalCap := min(int(totalPosts), max(300, opts.Users/2))
	recentCap := min(int(totalPosts), 400)
	hotPosts := make([]postMeta, 0, hotCap)
	normalPosts := make([]postMeta, 0, normalCap)
	recentPosts := make([]postMeta, 0, recentCap)

	hotStride := max(int64(1), totalPosts/int64(hotCap*3))
	normalStride := max(int64(1), totalPosts/int64(normalCap))

	userIDs := make([]int64, 0, unnestBatchSize)
	bodies := make([]string, 0, unnestBatchSize)
	createdAts := make([]time.Time, 0, unnestBatchSize)

	flush := func() error {
		if len(userIDs) == 0 {
			return nil
		}
		err := tx.Exec(`
			insert into posts (user_id, body, created_at)
			select * from unnest($1::bigint[], $2::text[], $3::timestamptz[])`,
			userIDs, bodies, createdAts).Error
		userIDs, bodies, createdAts = userIDs[:0], bodies[:0], createdAts[:0]
		return err
	}

	for i := int64(0); i < totalPosts; i++ {
		pid := i + 1
		uid := pickAuthor(i)
		role, _ := roleOf(uid)
		body, topic, tier := corpus.Post(role)
		ts := postTimestamp(i, totalPosts, anchor)
		stats.Observe(body, topic, tier)

		userIDs = append(userIDs, uid)
		bodies = append(bodies, body)
		createdAts = append(createdAts, ts)

		meta := postMeta{id: pid, authorID: uid, createdAt: ts}
		if len(hotPosts) < hotCap && (uid <= 65 || i%hotStride == 0) && i >= totalPosts/5 {
			if uid <= 20 || r.IntN(4) == 0 {
				hotPosts = append(hotPosts, meta)
			}
		} else if len(normalPosts) < normalCap && i%normalStride == 0 {
			normalPosts = append(normalPosts, meta)
		}
		if i >= totalPosts-int64(recentCap) {
			recentPosts = append(recentPosts, meta)
		}

		if len(userIDs) == unnestBatchSize {
			if err := flush(); err != nil {
				return nil, fmt.Errorf("insert posts: %w", err)
			}
		}
	}
	if err := flush(); err != nil {
		return nil, fmt.Errorf("insert posts: %w", err)
	}
	// 兜底：若热门帖池未满，从最新帖子尾部补齐（跳过已选帖子，避免 likes 主键冲突）。
	if len(hotPosts) < min(hotCap, 60) {
		used := make(map[int64]struct{}, len(hotPosts)+len(normalPosts))
		for _, p := range hotPosts {
			used[p.id] = struct{}{}
		}
		for _, p := range normalPosts {
			used[p.id] = struct{}{}
		}
		for i := len(recentPosts) - 1; i >= 0 && len(hotPosts) < min(hotCap, 60); i-- {
			if _, dup := used[recentPosts[i].id]; dup {
				continue
			}
			used[recentPosts[i].id] = struct{}{}
			hotPosts = append(hotPosts, recentPosts[i])
		}
	}
	// 将最新的热门帖排在前面，便于头部爆款同时出现在近期与热榜。
	slices.Reverse(hotPosts)

	fmt.Printf("%-14s %9d rows  %5.1fs\n", "posts", totalPosts, time.Since(start).Seconds())
	return &postResult{
		totalPosts:  totalPosts,
		hotPosts:    hotPosts,
		normalPosts: normalPosts,
		recentPosts: recentPosts,
	}, nil
}

// ---------------------------------------------------------------------------
// 4. Likes（偏斜分布：70% 热门爆款帖 + 30% 普通帖）
// ---------------------------------------------------------------------------

type likedPostSample struct {
	post   postMeta
	likers []int64
}

type likeResult struct {
	totalLikes   int64
	topPostLikes int
	notifSamples []likedPostSample
}

func insertLikes(
	tx *gorm.DB,
	opts Options,
	regularUsers int,
	hotPosts, normalPosts []postMeta,
	anchor time.Time,
) (*likeResult, error) {
	start := time.Now()
	r := rand.New(rand.NewPCG(opts.Seed, 3))
	targetLikes := int64(3 * opts.Users)
	hotBudget := targetLikes * 70 / 100
	normalBudget := targetLikes - hotBudget

	// 1) 为热门帖子分配 Zipf 偏斜点赞额度。
	hotCounts := make([]int, len(hotPosts))
	if len(hotPosts) > 1 {
		z := rand.NewZipf(r, 1.15, 3, uint64(len(hotPosts)-1))
		for i := int64(0); i < hotBudget; i++ {
			hotCounts[z.Uint64()]++
		}
	} else if len(hotPosts) == 1 {
		hotCounts[0] = int(hotBudget)
	}
	// 上限不超过可用用户数 - 1。
	maxLikers := regularUsers - 1
	for i := range hotCounts {
		if hotCounts[i] > maxLikers {
			hotCounts[i] = maxLikers
		}
	}

	// 2) 为普通帖子分配长尾点赞额度。
	normalCounts := make([]int, len(normalPosts))
	if len(normalPosts) > 0 {
		for i := int64(0); i < normalBudget; i++ {
			idx := r.IntN(len(normalPosts))
			if normalCounts[idx] < maxLikers {
				normalCounts[idx]++
			}
		}
	}

	postIDs := make([]int64, 0, unnestBatchSize)
	userIDs := make([]int64, 0, unnestBatchSize)
	createdAts := make([]time.Time, 0, unnestBatchSize)
	var totalLikes int64
	topPostLikes := 0

	flush := func() error {
		if len(postIDs) == 0 {
			return nil
		}
		err := tx.Exec(`
			insert into likes (post_id, user_id, created_at)
			select * from unnest($1::bigint[], $2::bigint[], $3::timestamptz[])`,
			postIDs, userIDs, createdAts).Error
		postIDs, userIDs, createdAts = postIDs[:0], userIDs[:0], createdAts[:0]
		return err
	}

	notifSamples := make([]likedPostSample, 0, min(len(hotPosts)+len(normalPosts), max(120, opts.Users/8)))
	notifSampleCap := cap(notifSamples)

	writePostLikes := func(pm postMeta, count int, recordSample bool) error {
		if count <= 0 {
			return nil
		}
		if count > topPostLikes {
			topPostLikes = count
		}
		seen := make(map[int64]struct{}, count)
		var sampleLikers []int64
		if recordSample && len(notifSamples) < notifSampleCap {
			sampleLikers = make([]int64, 0, min(count, 24))
		}
		afterSpan := anchor.Sub(pm.createdAt)
		if afterSpan < time.Minute {
			afterSpan = time.Minute
		}
		// 确定性且无冲突地抽样点赞者。
		for len(seen) < count {
			uid := int64(1 + r.IntN(regularUsers))
			if _, dup := seen[uid]; dup {
				continue
			}
			seen[uid] = struct{}{}
			ts := pm.createdAt.Add(time.Duration(r.Int64N(int64(afterSpan))))
			if ts.After(anchor) {
				ts = anchor
			}
			postIDs = append(postIDs, pm.id)
			userIDs = append(userIDs, uid)
			createdAts = append(createdAts, ts)
			totalLikes++
			if sampleLikers != nil && uid != pm.authorID && len(sampleLikers) < cap(sampleLikers) {
				sampleLikers = append(sampleLikers, uid)
			}
			if len(postIDs) == unnestBatchSize {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if len(sampleLikers) > 0 {
			notifSamples = append(notifSamples, likedPostSample{post: pm, likers: sampleLikers})
		}
		return nil
	}

	for i, pm := range hotPosts {
		if err := writePostLikes(pm, hotCounts[i], true); err != nil {
			return nil, fmt.Errorf("insert hot likes: %w", err)
		}
	}
	for i, pm := range normalPosts {
		if err := writePostLikes(pm, normalCounts[i], i%3 == 0); err != nil {
			return nil, fmt.Errorf("insert normal likes: %w", err)
		}
	}
	if err := flush(); err != nil {
		return nil, fmt.Errorf("insert likes flush: %w", err)
	}

	fmt.Printf("%-14s %9d rows  %5.1fs\n", "likes", totalLikes, time.Since(start).Seconds())
	return &likeResult{
		totalLikes:   totalLikes,
		topPostLikes: topPostLikes,
		notifSamples: notifSamples,
	}, nil
}

// ---------------------------------------------------------------------------
// 5. Comments（偏斜分布：根评论 + 二级回复 + @mention）
// ---------------------------------------------------------------------------

type commentResult struct {
	rootCount    int64
	replyCount   int64
	mentionCount int64
	roots        []rootCommentMeta
	replies      []replyCommentMeta
}

func insertComments(
	tx *gorm.DB,
	opts Options,
	regularUsers int,
	hotPosts, normalPosts []postMeta,
	anchor time.Time,
	corpus *Corpus,
) (*commentResult, error) {
	start := time.Now()
	r := rand.New(rand.NewPCG(opts.Seed, 4))
	totalTarget := int64(opts.Users)
	rootTarget := totalTarget * 70 / 100
	replyTarget := totalTarget - rootTarget

	var hotZipf *rand.Zipf
	if len(hotPosts) > 1 {
		hotZipf = rand.NewZipf(r, 1.15, 3, uint64(len(hotPosts)-1))
	}
	pickPost := func() postMeta {
		if len(hotPosts) > 0 && (len(normalPosts) == 0 || r.IntN(100) < 65) {
			if hotZipf != nil {
				return hotPosts[hotZipf.Uint64()]
			}
			return hotPosts[0]
		}
		return normalPosts[r.IntN(len(normalPosts))]
	}

	// 1) 插入根评论（id 严格 1..rootTarget）。
	postIDs := make([]int64, 0, unnestBatchSize)
	userIDs := make([]int64, 0, unnestBatchSize)
	bodies := make([]string, 0, unnestBatchSize)
	createdAts := make([]time.Time, 0, unnestBatchSize)

	flushRoots := func() error {
		if len(postIDs) == 0 {
			return nil
		}
		err := tx.Exec(`
			insert into comments (post_id, user_id, body, created_at)
			select * from unnest($1::bigint[], $2::bigint[], $3::text[], $4::timestamptz[])`,
			postIDs, userIDs, bodies, createdAts).Error
		postIDs, userIDs, bodies, createdAts = postIDs[:0], userIDs[:0], bodies[:0], createdAts[:0]
		return err
	}

	roots := make([]rootCommentMeta, 0, rootTarget)
	var mentionCount int64
	for i := int64(1); i <= rootTarget; i++ {
		pm := pickPost()
		author := int64(1 + r.IntN(regularUsers))
		var mentionUID int64
		var mentionHandle string
		if r.IntN(10) == 0 {
			cand := int64(1 + r.IntN(regularUsers))
			if cand != author && cand != pm.authorID {
				mentionUID = cand
				mentionHandle = fmt.Sprintf("user%d", cand)
				mentionCount++
			}
		}
		afterSpan := anchor.Sub(pm.createdAt)
		if afterSpan < 2*time.Minute {
			afterSpan = 2 * time.Minute
		}
		ts := pm.createdAt.Add(time.Duration(r.Int64N(int64(afterSpan / 2))))
		if ts.After(anchor) {
			ts = anchor
		}
		postIDs = append(postIDs, pm.id)
		userIDs = append(userIDs, author)
		bodies = append(bodies, corpus.Comment(mentionHandle))
		createdAts = append(createdAts, ts)

		roots = append(roots, rootCommentMeta{
			id:            i,
			postID:        pm.id,
			postAuthorID:  pm.authorID,
			authorID:      author,
			createdAt:     ts,
			mentionUserID: mentionUID,
		})
		if len(postIDs) == unnestBatchSize {
			if err := flushRoots(); err != nil {
				return nil, fmt.Errorf("insert root comments: %w", err)
			}
		}
	}
	if err := flushRoots(); err != nil {
		return nil, fmt.Errorf("insert root comments flush: %w", err)
	}

	// 2) 插入二级回复（id 严格 rootTarget+1..totalTarget）。
	rootIDs := make([]int64, 0, unnestBatchSize)
	parentIDs := make([]int64, 0, unnestBatchSize)
	replyToIDs := make([]int64, 0, unnestBatchSize)
	postIDs, userIDs, bodies, createdAts = postIDs[:0], userIDs[:0], bodies[:0], createdAts[:0]

	flushReplies := func() error {
		if len(postIDs) == 0 {
			return nil
		}
		err := tx.Exec(`
			insert into comments (post_id, user_id, root_id, parent_id, reply_to_user_id, body, created_at)
			select * from unnest($1::bigint[], $2::bigint[], $3::bigint[], $4::bigint[], $5::bigint[], $6::text[], $7::timestamptz[])`,
			postIDs, userIDs, rootIDs, parentIDs, replyToIDs, bodies, createdAts).Error
		postIDs, userIDs, rootIDs, parentIDs, replyToIDs, bodies, createdAts =
			postIDs[:0], userIDs[:0], rootIDs[:0], parentIDs[:0], replyToIDs[:0], bodies[:0], createdAts[:0]
		return err
	}

	var rootZipf *rand.Zipf
	if len(roots) > 1 {
		rootZipf = rand.NewZipf(r, 1.15, 5, uint64(len(roots)-1))
	}
	replies := make([]replyCommentMeta, 0, replyTarget)
	for i := int64(0); i < replyTarget && len(roots) > 0; i++ {
		cid := rootTarget + i + 1
		var rc rootCommentMeta
		if rootZipf != nil && r.IntN(100) < 60 {
			rc = roots[rootZipf.Uint64()]
		} else {
			rc = roots[r.IntN(len(roots))]
		}
		// 一半概率作者亲自回复，另一半概率由其他用户回复。
		author := int64(1 + r.IntN(regularUsers))
		if r.IntN(2) == 0 && rc.postAuthorID != rc.authorID {
			author = rc.postAuthorID
		}
		replyTo := rc.authorID
		var mentionUID int64
		var mentionHandle string
		if r.IntN(12) == 0 {
			cand := int64(1 + r.IntN(regularUsers))
			if cand != author && cand != rc.postAuthorID && cand != replyTo {
				mentionUID = cand
				mentionHandle = fmt.Sprintf("user%d", cand)
				mentionCount++
			}
		}
		afterSpan := anchor.Sub(rc.createdAt)
		if afterSpan < time.Minute {
			afterSpan = time.Minute
		}
		ts := rc.createdAt.Add(time.Duration(1 + r.Int64N(int64(afterSpan))))
		if ts.After(anchor) {
			ts = anchor
		}
		postIDs = append(postIDs, rc.postID)
		userIDs = append(userIDs, author)
		rootIDs = append(rootIDs, rc.id)
		parentIDs = append(parentIDs, rc.id)
		replyToIDs = append(replyToIDs, replyTo)
		bodies = append(bodies, corpus.Reply(mentionHandle))
		createdAts = append(createdAts, ts)

		replies = append(replies, replyCommentMeta{
			id:            cid,
			postID:        rc.postID,
			postAuthorID:  rc.postAuthorID,
			authorID:      author,
			replyToUserID: replyTo,
			createdAt:     ts,
			mentionUserID: mentionUID,
		})
		if len(postIDs) == unnestBatchSize {
			if err := flushReplies(); err != nil {
				return nil, fmt.Errorf("insert reply comments: %w", err)
			}
		}
	}
	if err := flushReplies(); err != nil {
		return nil, fmt.Errorf("insert reply comments flush: %w", err)
	}

	fmt.Printf("%-14s %9d rows  %5.1fs\n", "comments", rootTarget+int64(len(replies)), time.Since(start).Seconds())
	return &commentResult{
		rootCount:    rootTarget,
		replyCount:   int64(len(replies)),
		mentionCount: mentionCount,
		roots:        roots,
		replies:      replies,
	}, nil
}

// ---------------------------------------------------------------------------
// 6. Notifications（like 聚合 + comment + reply + mention + follow，区分已读/未读）
// ---------------------------------------------------------------------------

func insertNotifications(
	tx *gorm.DB,
	opts Options,
	followInfo *followResult,
	likeInfo *likeResult,
	commentInfo *commentResult,
	anchor time.Time,
) (NotificationSummary, error) {
	start := time.Now()
	targetTotal := max(400, (opts.Users*8)/10)
	rows := make([]notifRow, 0, targetTotal)
	likeActors := make([]likeActorRow, 0, targetTotal*2)

	// 1) 点赞聚合通知 + notification_like_actors（严格按 (post_id, actor_id) 去重）。
	for _, sample := range likeInfo.notifSamples {
		if len(sample.likers) == 0 {
			continue
		}
		pid := sample.post.id
		// 如果某帖点赞者 >= 4，拆为一条较早的已读聚合 + 一条较新的未读聚合；否则单条聚合。
		groups := [][]int64{sample.likers}
		if len(sample.likers) >= 4 {
			mid := len(sample.likers) / 2
			groups = [][]int64{sample.likers[:mid], sample.likers[mid:]}
		}
		for gIdx, likers := range groups {
			recent := make([]string, 0, min(3, len(likers)))
			for j := len(likers) - 1; j >= 0 && len(recent) < 3; j-- {
				recent = append(recent, fmt.Sprintf("user%d", likers[j]))
			}
			recentJSON, _ := json.Marshal(recent)
			ts := sample.post.createdAt.Add(time.Duration(gIdx+1) * 20 * time.Minute)
			if ts.After(anchor) {
				ts = anchor
			}
			pIDCopy := pid
			rows = append(rows, notifRow{
				userID:       sample.post.authorID,
				kind:         "like",
				actorID:      likers[len(likers)-1],
				postID:       &pIDCopy,
				actorCount:   int32(len(likers)),
				recentActors: string(recentJSON),
				createdAt:    ts,
			})
			for _, actor := range likers {
				likeActors = append(likeActors, likeActorRow{
					postID:    pid,
					actorID:   actor,
					createdAt: ts,
				})
			}
		}
	}

	// 2) 评论、回复与 @提及通知（采样控制总量）。
	commentBudget := targetTotal * 45 / 100
	commentStep := max(1, len(commentInfo.roots)/max(1, commentBudget/2))
	for i := 0; i < len(commentInfo.roots) && len(rows) < targetTotal; i += commentStep {
		rc := commentInfo.roots[i]
		if rc.postAuthorID != rc.authorID {
			pid := rc.postID
			cid := rc.id
			rows = append(rows, notifRow{
				userID:       rc.postAuthorID,
				kind:         "comment",
				actorID:      rc.authorID,
				postID:       &pid,
				commentID:    &cid,
				actorCount:   1,
				recentActors: "[]",
				createdAt:    rc.createdAt,
			})
		}
		if rc.mentionUserID > 0 {
			pid := rc.postID
			cid := rc.id
			rows = append(rows, notifRow{
				userID:       rc.mentionUserID,
				kind:         "mention",
				actorID:      rc.authorID,
				postID:       &pid,
				commentID:    &cid,
				actorCount:   1,
				recentActors: "[]",
				createdAt:    rc.createdAt,
			})
		}
	}
	replyStep := max(1, len(commentInfo.replies)/max(1, commentBudget/2))
	for i := 0; i < len(commentInfo.replies) && len(rows) < targetTotal; i += replyStep {
		rp := commentInfo.replies[i]
		if rp.replyToUserID != rp.authorID {
			pid := rp.postID
			cid := rp.id
			rows = append(rows, notifRow{
				userID:       rp.replyToUserID,
				kind:         "reply",
				actorID:      rp.authorID,
				postID:       &pid,
				commentID:    &cid,
				actorCount:   1,
				recentActors: "[]",
				createdAt:    rp.createdAt,
			})
		}
		if rp.postAuthorID != rp.authorID && rp.postAuthorID != rp.replyToUserID {
			pid := rp.postID
			cid := rp.id
			rows = append(rows, notifRow{
				userID:       rp.postAuthorID,
				kind:         "comment",
				actorID:      rp.authorID,
				postID:       &pid,
				commentID:    &cid,
				actorCount:   1,
				recentActors: "[]",
				createdAt:    rp.createdAt,
			})
		}
		if rp.mentionUserID > 0 {
			pid := rp.postID
			cid := rp.id
			rows = append(rows, notifRow{
				userID:       rp.mentionUserID,
				kind:         "mention",
				actorID:      rp.authorID,
				postID:       &pid,
				commentID:    &cid,
				actorCount:   1,
				recentActors: "[]",
				createdAt:    rp.createdAt,
			})
		}
	}

	// 3) 关注通知（按 (user_id, actor_id) 去重，确保头部大 V user1 有 >100 条未读测试 99+ 封顶）。
	seenFollow := make(map[int64]bool, len(followInfo.followSamples))
	pairKey := func(u, a int64) int64 { return (u << 32) | a }
	for idx, edge := range followInfo.followSamples {
		if edge.b != 1 && len(rows) >= targetTotal+250 {
			break
		}
		if edge.a == edge.b || seenFollow[pairKey(edge.b, edge.a)] {
			continue
		}
		seenFollow[pairKey(edge.b, edge.a)] = true
		ts := anchor.Add(-time.Duration(len(followInfo.followSamples)-idx) * time.Minute)
		if ts.Before(anchor.Add(-60 * 24 * time.Hour)) {
			ts = anchor.Add(-60*24*time.Hour + time.Duration(idx)*time.Second)
		}
		rows = append(rows, notifRow{
			userID:       edge.b,
			kind:         "follow",
			actorID:      edge.a,
			actorCount:   1,
			recentActors: "[]",
			createdAt:    ts,
		})
	}

	// 按时间正序排列，再按每个用户将较早约 60% 设为已读、较新约 40% 保留未读。
	// 对于 user1（头号大 V），确保最新至少 110 条保持未读以测试 99+ 封顶。
	slices.SortStableFunc(rows, func(x, y notifRow) int {
		if c := x.createdAt.Compare(y.createdAt); c != 0 {
			return c
		}
		if c := cmp.Compare(x.userID, y.userID); c != 0 {
			return c
		}
		return cmp.Compare(x.actorID, y.actorID)
	})

	userIndices := make(map[int64][]int)
	for i, row := range rows {
		userIndices[row.userID] = append(userIndices[row.userID], i)
	}
	var unreadTotal, readTotal, maxUnread, over99 int64
	byKind := map[string]int64{}
	for uid, idxs := range userIndices {
		n := len(idxs)
		readCutoff := n * 60 / 100
		if uid == 1 && n > 110 {
			readCutoff = n - 110
		} else if n == 1 && uid%2 == 0 {
			readCutoff = 0
		}
		for pos, rowIdx := range idxs {
			if pos < readCutoff {
				rt := rows[rowIdx].createdAt.Add(15 * time.Minute)
				if rt.After(anchor) {
					rt = anchor
				}
				rows[rowIdx].readAt = &rt
				readTotal++
			} else {
				unreadTotal++
			}
		}
		uUnread := int64(n - readCutoff)
		if uUnread > maxUnread {
			maxUnread = uUnread
		}
		if uUnread > 99 {
			over99++
		}
	}
	for _, row := range rows {
		byKind[row.kind]++
	}

	// 批量写入 notifications。
	userIDs := make([]int64, 0, unnestBatchSize)
	kinds := make([]string, 0, unnestBatchSize)
	actorIDs := make([]int64, 0, unnestBatchSize)
	postIDs := make([]*int64, 0, unnestBatchSize)
	commentIDs := make([]*int64, 0, unnestBatchSize)
	actorCounts := make([]int32, 0, unnestBatchSize)
	recentActors := make([]string, 0, unnestBatchSize)
	createdAts := make([]time.Time, 0, unnestBatchSize)
	readAts := make([]*time.Time, 0, unnestBatchSize)

	flushNotifs := func() error {
		if len(userIDs) == 0 {
			return nil
		}
		err := tx.Exec(`
			insert into notifications (user_id, kind, actor_id, post_id, comment_id, actor_count, recent_actors, created_at, read_at)
			select * from unnest($1::bigint[], $2::text[], $3::bigint[], $4::bigint[], $5::bigint[], $6::int[], $7::jsonb[], $8::timestamptz[], $9::timestamptz[])`,
			userIDs, kinds, actorIDs, postIDs, commentIDs, actorCounts, recentActors, createdAts, readAts).Error
		userIDs, kinds, actorIDs, postIDs, commentIDs, actorCounts, recentActors, createdAts, readAts =
			userIDs[:0], kinds[:0], actorIDs[:0], postIDs[:0], commentIDs[:0], actorCounts[:0], recentActors[:0], createdAts[:0], readAts[:0]
		return err
	}

	for _, row := range rows {
		userIDs = append(userIDs, row.userID)
		kinds = append(kinds, row.kind)
		actorIDs = append(actorIDs, row.actorID)
		postIDs = append(postIDs, row.postID)
		commentIDs = append(commentIDs, row.commentID)
		actorCounts = append(actorCounts, row.actorCount)
		recentActors = append(recentActors, row.recentActors)
		createdAts = append(createdAts, row.createdAt)
		readAts = append(readAts, row.readAt)
		if len(userIDs) == unnestBatchSize {
			if err := flushNotifs(); err != nil {
				return NotificationSummary{}, fmt.Errorf("insert notifications: %w", err)
			}
		}
	}
	if err := flushNotifs(); err != nil {
		return NotificationSummary{}, fmt.Errorf("insert notifications flush: %w", err)
	}

	// 批量写入 notification_like_actors。
	laPosts := make([]int64, 0, unnestBatchSize)
	laActors := make([]int64, 0, unnestBatchSize)
	laTimes := make([]time.Time, 0, unnestBatchSize)
	flushLikeActors := func() error {
		if len(laPosts) == 0 {
			return nil
		}
		err := tx.Exec(`
			insert into notification_like_actors (post_id, actor_id, created_at)
			select * from unnest($1::bigint[], $2::bigint[], $3::timestamptz[])`,
			laPosts, laActors, laTimes).Error
		laPosts, laActors, laTimes = laPosts[:0], laActors[:0], laTimes[:0]
		return err
	}
	for _, la := range likeActors {
		laPosts = append(laPosts, la.postID)
		laActors = append(laActors, la.actorID)
		laTimes = append(laTimes, la.createdAt)
		if len(laPosts) == unnestBatchSize {
			if err := flushLikeActors(); err != nil {
				return NotificationSummary{}, fmt.Errorf("insert notification_like_actors: %w", err)
			}
		}
	}
	if err := flushLikeActors(); err != nil {
		return NotificationSummary{}, fmt.Errorf("insert notification_like_actors flush: %w", err)
	}

	fmt.Printf("%-14s %9d rows  %5.1fs\n", "notifications", len(rows), time.Since(start).Seconds())
	return NotificationSummary{
		Total:       int64(len(rows)),
		Unread:      unreadTotal,
		Read:        readTotal,
		LikeActors:  int64(len(likeActors)),
		ByKind:      byKind,
		MaxUnread:   maxUnread,
		Over99Users: over99,
	}, nil
}

// ---------------------------------------------------------------------------
// 7. Direct Messages（互关多轮会话 + 非互关陌生人单条限额消息）
// ---------------------------------------------------------------------------

func insertDirectMessages(
	tx *gorm.DB,
	opts Options,
	followInfo *followResult,
	anchor time.Time,
	corpus *Corpus,
) (DirectMessageSummary, error) {
	start := time.Now()
	r := rand.New(rand.NewPCG(opts.Seed, 5))
	targetTotal := max(150, opts.Users/4)
	mutualTarget := targetTotal * 70 / 100
	strangerTarget := targetTotal - mutualTarget

	dms := make([]dmRow, 0, targetTotal+32)
	var summary DirectMessageSummary
	var seq int64

	// 1) 互关多轮会话
	for _, pair := range followInfo.mutualPairs {
		if summary.MutualMessages >= int64(mutualTarget) {
			break
		}
		turns := corpus.MutualDialogue()
		baseTime := anchor.Add(-time.Duration(1+r.IntN(30*24)) * time.Hour)
		unreadTail := r.IntN(3) // 末尾 0~2 条未读
		for idx, body := range turns {
			sender, recipient := pair.a, pair.b
			if idx%2 == 1 {
				sender, recipient = pair.b, pair.a
			}
			ts := baseTime.Add(time.Duration(idx*7+1) * time.Minute)
			if ts.After(anchor) {
				ts = anchor
			}
			var readAt *time.Time
			if idx < len(turns)-unreadTail {
				rt := ts.Add(3 * time.Minute)
				if rt.After(anchor) {
					rt = anchor
				}
				readAt = &rt
				summary.ReadMessages++
			} else {
				summary.UnreadMessages++
			}
			seq++
			dms = append(dms, dmRow{
				senderID:    sender,
				recipientID: recipient,
				clientID:    fmt.Sprintf("seed-dm-%d", seq),
				body:        body,
				createdAt:   ts,
				readAt:      readAt,
			})
			summary.MutualMessages++
		}
		summary.MutualThreads++
	}

	// 2) 非互关陌生人消息（严格遵守每方向最多 1 条消息业务规则）。
	for _, pair := range followInfo.strangerPairs {
		if summary.StrangerMessages >= int64(strangerTarget) {
			break
		}
		first, reply := corpus.StrangerMessage()
		ts := anchor.Add(-time.Duration(1+r.IntN(14*24)) * time.Hour)
		withReply := r.IntN(2) == 0

		var firstReadAt *time.Time
		if withReply || r.IntN(3) == 0 {
			rt := ts.Add(12 * time.Minute)
			if rt.After(anchor) {
				rt = anchor
			}
			firstReadAt = &rt
			summary.ReadMessages++
		} else {
			summary.UnreadMessages++
		}
		seq++
		dms = append(dms, dmRow{
			senderID:    pair.a,
			recipientID: pair.b,
			clientID:    fmt.Sprintf("seed-dm-%d", seq),
			body:        first,
			createdAt:   ts,
			readAt:      firstReadAt,
		})
		summary.StrangerMessages++

		if withReply {
			replyTS := ts.Add(25 * time.Minute)
			if replyTS.After(anchor) {
				replyTS = anchor
			}
			var replyReadAt *time.Time
			if r.IntN(2) == 0 {
				rt := replyTS.Add(10 * time.Minute)
				if rt.After(anchor) {
					rt = anchor
				}
				replyReadAt = &rt
				summary.ReadMessages++
			} else {
				summary.UnreadMessages++
			}
			seq++
			dms = append(dms, dmRow{
				senderID:    pair.b,
				recipientID: pair.a,
				clientID:    fmt.Sprintf("seed-dm-%d", seq),
				body:        reply,
				createdAt:   replyTS,
				readAt:      replyReadAt,
			})
			summary.StrangerMessages++
		}
		summary.StrangerThreads++
	}

	slices.SortStableFunc(dms, func(x, y dmRow) int {
		if c := x.createdAt.Compare(y.createdAt); c != 0 {
			return c
		}
		return cmp.Compare(x.clientID, y.clientID)
	})
	summary.Total = int64(len(dms))

	senders := make([]int64, 0, unnestBatchSize)
	recipients := make([]int64, 0, unnestBatchSize)
	clientIDs := make([]string, 0, unnestBatchSize)
	bodies := make([]string, 0, unnestBatchSize)
	createdAts := make([]time.Time, 0, unnestBatchSize)
	readAts := make([]*time.Time, 0, unnestBatchSize)

	flush := func() error {
		if len(senders) == 0 {
			return nil
		}
		err := tx.Exec(`
			insert into direct_messages (sender_id, recipient_id, client_id, body, created_at, read_at)
			select * from unnest($1::bigint[], $2::bigint[], $3::text[], $4::text[], $5::timestamptz[], $6::timestamptz[])`,
			senders, recipients, clientIDs, bodies, createdAts, readAts).Error
		senders, recipients, clientIDs, bodies, createdAts, readAts =
			senders[:0], recipients[:0], clientIDs[:0], bodies[:0], createdAts[:0], readAts[:0]
		return err
	}

	for _, dm := range dms {
		senders = append(senders, dm.senderID)
		recipients = append(recipients, dm.recipientID)
		clientIDs = append(clientIDs, dm.clientID)
		bodies = append(bodies, dm.body)
		createdAts = append(createdAts, dm.createdAt)
		readAts = append(readAts, dm.readAt)
		if len(senders) == unnestBatchSize {
			if err := flush(); err != nil {
				return DirectMessageSummary{}, fmt.Errorf("insert direct_messages: %w", err)
			}
		}
	}
	if err := flush(); err != nil {
		return DirectMessageSummary{}, fmt.Errorf("insert direct_messages flush: %w", err)
	}

	fmt.Printf("%-14s %9d rows  %5.1fs\n", "direct_msgs", len(dms), time.Since(start).Seconds())
	return summary, nil
}

// queryStorageStats 查询当前数据库与核心业务表的实际磁盘占用（含索引与 TOAST）。
func queryStorageStats(db *gorm.DB) (StorageSummary, error) {
	var totalBytes int64
	if err := db.Raw("select pg_database_size(current_database())").Row().Scan(&totalBytes); err != nil {
		return StorageSummary{}, err
	}
	tables := []string{
		"users", "follows", "posts", "likes", "comments",
		"notifications", "notification_like_actors", "direct_messages", "post_media",
	}
	tableBytes := make(map[string]int64, len(tables))
	for _, tbl := range tables {
		var sz int64
		if err := db.Raw("select pg_total_relation_size(?::regclass)", tbl).Row().Scan(&sz); err != nil {
			return StorageSummary{}, err
		}
		tableBytes[tbl] = sz
	}
	return StorageSummary{
		DatabaseBytes: totalBytes,
		TableBytes:    tableBytes,
	}, nil
}
