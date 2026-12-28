package main

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"unicode/utf8"
)

// Topic 表示中文帖子的内容主题分类。
type Topic string

const (
	TopicDaily  Topic = "daily"  // 日常动态
	TopicTech   Topic = "tech"   // 技术分享
	TopicCampus Topic = "campus" // 校园生活
	TopicPhoto  Topic = "photo"  // 摄影内容
)

// LengthTier 表示中文帖子的长度档位。
type LengthTier string

const (
	LenShort  LengthTier = "short"  // 短帖（约 15–40 字）
	LenMedium LengthTier = "medium" // 中帖（约 45–110 字）
	LenLong   LengthTier = "long"   // 长帖（约 120–240 字）
)

// UserRole 表示用户在社区中的活跃度与影响力分层。
type UserRole uint8

const (
	RoleNormal UserRole = iota
	RoleActive
	RoleCelebrity
	RoleProbe
)

const (
	maxPostRunes    = 280
	maxBioRunes     = 160
	maxCommentRunes = 280
	maxHistRunes    = 281
	maxHistBytes    = 1121 // 280 * 4 + 1
)

// TextStats 使用固定大小频次桶在 O(1) 空间内精确统计数百万条正文的字符长度与 UTF-8 字节分布。
type TextStats struct {
	Count        int64
	TotalRunes   int64
	TotalBytes   int64
	MinRunes     int
	MaxRunes     int
	MinBytes     int
	MaxBytes     int
	runeHist     [maxHistRunes]int64
	byteHist     [maxHistBytes]int64
	TopicCounts  map[Topic]int64
	LengthCounts map[LengthTier]int64
}

func newTextStats() *TextStats {
	return &TextStats{
		TopicCounts:  make(map[Topic]int64, 4),
		LengthCounts: make(map[LengthTier]int64, 3),
	}
}

func (s *TextStats) Observe(body string, topic Topic, tier LengthTier) {
	runes := utf8.RuneCountInString(body)
	bytes := len(body)
	if s.Count == 0 {
		s.MinRunes, s.MaxRunes = runes, runes
		s.MinBytes, s.MaxBytes = bytes, bytes
	} else {
		if runes < s.MinRunes {
			s.MinRunes = runes
		}
		if runes > s.MaxRunes {
			s.MaxRunes = runes
		}
		if bytes < s.MinBytes {
			s.MinBytes = bytes
		}
		if bytes > s.MaxBytes {
			s.MaxBytes = bytes
		}
	}
	s.Count++
	s.TotalRunes += int64(runes)
	s.TotalBytes += int64(bytes)
	if runes >= 0 && runes < len(s.runeHist) {
		s.runeHist[runes]++
	}
	if bytes >= 0 && bytes < len(s.byteHist) {
		s.byteHist[bytes]++
	}
	s.TopicCounts[topic]++
	s.LengthCounts[tier]++
}

func percentileFromHist(hist []int64, total int64, pct float64) int {
	if total <= 0 {
		return 0
	}
	target := int64(float64(total)*pct + 0.999999)
	if target < 1 {
		target = 1
	}
	if target > total {
		target = total
	}
	var acc int64
	for val, c := range hist {
		acc += c
		if acc >= target {
			return val
		}
	}
	return len(hist) - 1
}

// TextDistribution 是用于摘要输出与基准对比的序列化结构。
type TextDistribution struct {
	Count           int64                `json:"count"`
	RunesMin        int                  `json:"runes_min"`
	RunesAvg        float64              `json:"runes_avg"`
	RunesP50        int                  `json:"runes_p50"`
	RunesP90        int                  `json:"runes_p90"`
	RunesP95        int                  `json:"runes_p95"`
	RunesP99        int                  `json:"runes_p99"`
	RunesMax        int                  `json:"runes_max"`
	BytesMin        int                  `json:"bytes_min"`
	BytesAvg        float64              `json:"bytes_avg"`
	BytesP50        int                  `json:"bytes_p50"`
	BytesP90        int                  `json:"bytes_p90"`
	BytesP95        int                  `json:"bytes_p95"`
	BytesP99        int                  `json:"bytes_p99"`
	BytesMax        int                  `json:"bytes_max"`
	BytesPerRuneAvg float64              `json:"bytes_per_rune_avg"`
	TotalUTF8Bytes  int64                `json:"total_utf8_bytes"`
	ByTopic         map[Topic]int64      `json:"by_topic"`
	ByLength        map[LengthTier]int64 `json:"by_length"`
}

func (s *TextStats) Snapshot() TextDistribution {
	if s == nil || s.Count == 0 {
		return TextDistribution{
			ByTopic:  map[Topic]int64{},
			ByLength: map[LengthTier]int64{},
		}
	}
	avgRunes := float64(s.TotalRunes) / float64(s.Count)
	avgBytes := float64(s.TotalBytes) / float64(s.Count)
	bpr := 0.0
	if s.TotalRunes > 0 {
		bpr = float64(s.TotalBytes) / float64(s.TotalRunes)
	}
	byTopic := make(map[Topic]int64, len(s.TopicCounts))
	for k, v := range s.TopicCounts {
		byTopic[k] = v
	}
	byLen := make(map[LengthTier]int64, len(s.LengthCounts))
	for k, v := range s.LengthCounts {
		byLen[k] = v
	}
	return TextDistribution{
		Count:           s.Count,
		RunesMin:        s.MinRunes,
		RunesAvg:        avgRunes,
		RunesP50:        percentileFromHist(s.runeHist[:], s.Count, 0.50),
		RunesP90:        percentileFromHist(s.runeHist[:], s.Count, 0.90),
		RunesP95:        percentileFromHist(s.runeHist[:], s.Count, 0.95),
		RunesP99:        percentileFromHist(s.runeHist[:], s.Count, 0.99),
		RunesMax:        s.MaxRunes,
		BytesMin:        s.MinBytes,
		BytesAvg:        avgBytes,
		BytesP50:        percentileFromHist(s.byteHist[:], s.Count, 0.50),
		BytesP90:        percentileFromHist(s.byteHist[:], s.Count, 0.90),
		BytesP95:        percentileFromHist(s.byteHist[:], s.Count, 0.95),
		BytesP99:        percentileFromHist(s.byteHist[:], s.Count, 0.99),
		BytesMax:        s.MaxBytes,
		BytesPerRuneAvg: bpr,
		TotalUTF8Bytes:  s.TotalBytes,
		ByTopic:         byTopic,
		ByLength:        byLen,
	}
}

// ---------------------------------------------------------------------------
// 大学生与年轻用户社区中文语料库
// ---------------------------------------------------------------------------

var (
	nickExact = []string{
		"海边散步", "今天也要早睡", "晚风吹过操场", "图书馆常驻民",
		"橘子汽水加冰", "早八困难户", "胶片小记", "咖啡续命中",
		"周末去拍照", "代码写到天亮", "落日收集家", "自习室靠窗位",
		"林荫道骑行", "北门烤冷面", "熬夜修Bug", "微风与晴空",
		"二分查找练习生", "校园猫咪观察员", "雨后彩虹", "慢热星人",
	}

	nickPrefixes = []string{
		"海边", "傍晚", "午后", "微风", "晴空", "南湖", "东区", "西门",
		"橘子", "青柠", "芝士", "焦糖", "拿铁", "抹茶", "胶片", "像素",
		"熬夜", "早起", "慢热", "半糖", "失眠", "周末", "雨天", "晚霞",
		"星光", "山谷", "绿茶", "云朵", "林荫", "操场", "北风", "初夏",
	}

	nickSuffixes = []string{
		"散步", "早睡", "记事", "漫游", "旅人", "同学", "观察员", "收藏家",
		"练习生", "小分队", "摄影师", "写代码", "喝美式", "去自习", "看落日", "吹晚风",
		"打工人", "干饭人", "笔记君", "随手拍", "猫奴", "骑行者", "阅读者", "发呆中",
		"小透明", "研究所", "日记本", "手账", "拾光", "追风", "日常", "计划",
	}

	majors = []string{
		"计算机专业大三", "软件工程大二", "人工智能方向研一", "数据科学大四",
		"数字媒体技术大三", "电子信息工程大二", "交互设计专业", "新闻传播大三",
		"网络安全方向", "自动化专业大三", "数学与应用数学大二", "金融科技大三",
	}

	bioInterests = []string{
		"记录学习和生活。",
		"分享后端开发笔记和日常碎片。",
		"喜欢拍照、听歌和逛校园食堂。",
		"正在准备秋招与开源项目实践。",
		"热爱 Go、数据库调优和胶片摄影。",
		"平时刷刷技术帖，周末去公园扫街。",
		"记录每天的早八、自习室和操场晚霞。",
		"偶尔写点踩坑复盘，欢迎一起交流。",
		"专注分布式系统学习，顺便分享书单和咖啡。",
		"保持好奇心，慢慢把想做的项目做完。",
	}

	celebBios = []string{
		"全栈与分布式系统笔记博主，专注 Go、PostgreSQL、Redis 工程实战与压测复盘。",
		"校园摄影社社长，常用 35mm 定焦记录操场晚霞、四季光影和城市街拍。",
		"后端开发学习者，长期整理并发控制、缓存架构与容器部署经验，欢迎留言讨论。",
		"计算机系在读，分享课程设计、开源项目拆解和高效自习方法。",
		"热爱生活与技术，每周更新两篇长文笔记，也会随手发点食堂测评和风景照。",
		"年轻开发者社区活跃作者，记录从 0 到 1 搭建高并发信息流服务的全过程。",
	}

	// ---- 日常动态 ----
	dailyShort = []string{
		"今天在图书馆待了一下午，终于把课程设计写完了。",
		"早八居然没有迟到，奖励自己一杯冰美式。",
		"戴上耳机在操场走了五圈，感觉整个人轻松多了。",
		"今天也要早睡，手机先放到书桌对面充电。",
		"雨后的空气真舒服，回宿舍路上顺便买了热豆浆。",
		"整理完桌面和待办清单，突然又有了继续学习的动力。",
		"午休睡了二十分钟，下午写代码效率明显高了不少。",
		"周末终于有空把收藏夹里的那部纪录片看完了。",
		"傍晚骑车绕着湖边转了一圈，风吹过来特别治愈。",
		"新换的键盘轴体手感很清脆，敲文档都变成一种享受。",
	}

	dailyDetails = []string{
		"一开始怎么都静不下心，把手机开成专注模式放在包里后，连续推进了三个小时。",
		"顺手把这周拖延的几件小事一起勾掉了，晚上终于不用带着焦虑入睡。",
		"窗外刚好下起小雨，听着雨声配上一杯热茶，感觉时间都慢了下来。",
		"和室友边散步边聊了半小时毕业后的打算，虽然还有点迷茫但踏实了不少。",
		"原本计划只待一小时，结果状态来了不知不觉写到了闭馆音乐响起。",
		"把之前乱七八糟的笔记按主题重新归档，找资料再也不用翻半天聊天记录。",
		"顺路在便利店买到了刚烤好的红薯，热乎乎捧在手里很有秋天的味道。",
		"晚上回去准备煮一碗番茄鸡蛋面，再看半小时闲书就关灯睡觉。",
	}

	dailyClosings = []string{
		"明天继续按自己的节奏慢慢往前走。",
		"大家今天过得怎么样？有没有什么小确幸？",
		"看来规律作息真的比熬夜突击管用太多了。",
		"希望下周也能保持这种不紧不慢的好状态。",
		"有时候不用想太远，把眼前这一步做好就够了。",
		"记录一下今天的好心情，以后翻回来还能笑出来。",
	}

	// ---- 技术分享 ----
	techShort = []string{
		"最近在学习 Go 的并发控制，整理了一些实践经验。",
		"刚用 EXPLAIN ANALYZE 排查完一条慢查询，复合索引顺序太关键了。",
		"给 Redis 缓存加上 singleflight 和随机 TTL 之后，冷启动抖动明显降下来了。",
		"今天终于把 WSL 里的 Docker Compose 主从复制和监控面板跑通了。",
		"写 Go 单测时打开 -race 参数，果然提前抓到了一个隐藏的数据竞争。",
		"试了一下 PostgreSQL 的 unnest 批量写入，比逐条插入快了一个数量级。",
		"前端用 React Query 做游标分页，列表刷新和乐观更新顺滑很多。",
		"做压测之前一定要先固定随机种子和数据摘要，不然前后对比根本说不清。",
		"排查了一下午连接池超时，最后发现是慢请求把读写连接全占满了。",
		"把接口超时和退避重试加上之后，依赖偶发抖动时服务稳了不少。",
	}

	techDetails = []string{
		"之前直接用带缓冲 channel 配合 goroutine 处理批量任务，并发一高内存就飙升；改成固定 worker 池加 context 取消后，吞吐更稳而且退出时不会泄漏协程。",
		"对比了推扩散和读扩散的边界，发现关注大量大 V 时一次并发回源很容易把数据库打满；限制单次冷启动重建预算后，P95 延迟从一百多毫秒降到十几毫秒。",
		"在 PostgreSQL 里做点赞榜翻页时，单靠 likes_count 排序会因为同赞数漏项或重复，改用 (likes_count, id) 元组游标加联合索引后分页完全稳定。",
		"这次把中文 UTF-8 正文长度和实际字节占用也统计进了基准报告，中文每字约 3 字节，网络传输、缓存内存和索引页占用都要和英文数据区分评估。",
		"用 Prometheus 搭配 Grafana 观察连接池等待和缓存命中率后，很多凭直觉猜出来的瓶颈其实并不是真正的热点，还是得靠实测数据说话。",
		"对象存储上传链路拆成了魔数校验、分片校验和后台异步转码三段，避免大视频上传直接拖垮 API 的读写超时。",
		"处理点赞和取消赞乱序事件时，引入按 (user_id, post_id) 递增序号的条件更新，就算消息重投或者延迟到达也能保证最终状态正确。",
		"私信并发发送时用事务级用户对建议锁串行化互关状态和首条消息校验，既能防并发绕过额度，又不会把无关用户锁在一起。",
	}

	techClosings = []string{
		"踩坑记录已经同步到笔记里了，有做过类似优化的同学欢迎交流思路。",
		"下一步打算在中型数据集上补跑一轮混合读写压测，看看 P99 表现。",
		"代码写完跑一遍基准对比，比空想架构方案收获大得多。",
		"如果你也在折腾 Go 和 PostgreSQL，强烈建议先学会看执行计划和锁等待。",
		"感觉工程能力就是在一次次定位慢查询和排查并发边界里磨出来的。",
	}

	// ---- 校园生活 ----
	campusShort = []string{
		"食堂二楼新开的窗口有人去试过吗？",
		"今天选课系统居然没卡，顺利抢到了想要的摄影选修课！",
		"图书馆四楼靠南的插座座位一到期末周就得七点半来占。",
		"教学楼门口那只橘猫今天又在晒太阳，摸头还会主动蹭手。",
		"实验楼机房空调开得也太足了，下次来上机一定带件外套。",
		"社团招新广场今天好热闹，路过顺手领了一堆可爱贴纸。",
		"下周就要交操作系统大作业了，宿舍四个人今晚集体通宵赶报告。",
		"体育课一千米测完腿已经不是自己的了，但总算及格过关。",
		"快递站今天居然不用排队，取完包裹感觉像中了奖一样开心。",
		"宿舍楼下的糖水铺恢复营业了，芒果西米露还是熟悉的味道。",
	}

	campusDetails = []string{
		"听说二楼新窗口的番茄牛腩面和铁板拌饭分量很足，中午下课过去排队已经绕了两圈，决定明天十一点半错峰去尝尝。",
		"今天专业课老师讲案例特别细致，课后答疑还顺手帮我们看了下课程设计的架构图，收获比自己埋头查文档大太多。",
		"刚路过林荫道看到毕业班的学长学姐在拍学士服合照，突然觉得大学四年过得真快，得好好珍惜在校园里的每一天。",
		"晚上在宿舍和室友一起点了份炸鸡配冰可乐，一边复盘今天踩过的代码坑一边聊天，疲惫瞬间消散了一半。",
		"图书馆一楼大厅新添了几排自习圆桌和护眼台灯，晚上八点以后氛围特别好，大家都在安安静静看书刷题。",
		"今天社团例会讨论了周末去植物园外拍的路线，还顺便认识了几个同样喜欢研究复古胶片的新同学。",
	}

	campusClosings = []string{
		"求吃过的同学来排个雷或者安利一下必点菜！",
		"有没有同校的同学周末一起去图书馆互相监督复习？",
		"大学生活虽然有时候忙得焦头烂额，但这些小片段真的很珍贵。",
		"明天早八记得互相叫起床，千万别再睡过头了。",
		"欢迎评论区分享你们学校最好吃的隐藏窗口。",
	}

	// ---- 摄影内容 ----
	photoShort = []string{
		"傍晚操场的晚霞，今天的天空特别漂亮。",
		"雨后校园的石板路倒映着路灯，随手一拍都很有电影感。",
		"下午四点教学楼走廊的斜射光影，刚好落在窗台绿植上。",
		"带着定焦镜头去海边守了一场日落，云层被染成了橘粉色。",
		"夜景长曝光拍到了车流光轨，三脚架没白背这一路。",
		"初夏林荫道满眼都是清透的绿色，微风吹过树叶沙沙响。",
		"翻出去年拍的一卷负片扫描件，胶片的颗粒质感还是那么迷人。",
		"清晨六点半的校园安静得像幅画，薄雾还没完全散开。",
		"给校园里的小橘猫拍了一组特写，它居然非常配合地看镜头。",
		"顶楼天台的蓝调时刻只有短短十五分钟，幸好提前架好了相机。",
	}

	photoDetails = []string{
		"今天下课走出教学楼抬头一看，整片西边天空从浅紫过渡到炽热的橘红色，跑道上跑步和散步的人影被拉得很长，赶紧举起相机连拍了好几张。",
		"刻意把曝光补偿往下压了半档，保留高光里云层的层次感，后期只微调了色温和阴影，就呈现出非常干净的暖色调氛围。",
		"用 50mm 镜头贴近水面低角度取景，路灯暖黄的倒影和深蓝色的夜空形成很舒服的冷暖对比，下次打算再试着拍一组雨夜人物。",
		"这组照片特意保留了画面里的留白和建筑几何线条，让光影自己讲故事，相比堆满元素的大场景反而更耐看。",
		"为了等光线穿过树梢那一刻在长椅上坐了快半小时，果然好照片一半靠构图一半靠耐心等待。",
		"最近越来越喜欢用手机直出加轻量调色记录日常，不需要每次都背很重的设备，随时能捕捉到打动自己的瞬间最重要。",
	}

	photoClosings = []string{
		"调色参数记在笔记里了，想看原图对比的话评论区告诉我。",
		"好天气真的让人忍不住多按几次快门。",
		"周末打算再去老街扫街，顺便练练抓拍节奏。",
		"你们相册里最喜欢的一张晚霞照片是在哪里拍的？",
		"希望这组光影也能给刚忙完一天的你带来一点放松。",
	}

	// ---- 评论与回复 ----
	commentTemplates = []string{
		"这个思路不错，我也准备试试。",
		"写得很清楚，已收藏，周末复现一下。",
		"请问这个方案在数据量放大十倍之后还稳吗？",
		"太真实了，刚刚我也踩了完全一样的坑。",
		"食堂二楼那个新窗口我中午去吃了，番茄牛腩面挺推荐的！",
		"这张晚霞配色绝了，天空的渐变层次太舒服了。",
		"同款图书馆靠窗位，下午阳光照进来特别容易犯困哈哈。",
		"学到了！之前一直没注意联合索引的字段顺序。",
		"感谢分享，正好课程设计要用到这部分知识。",
		"早八人表示狠狠共情了，今天也是靠冰美式续命。",
		"构图很干净，求问用的什么焦段拍的？",
		"赞同，先把基准指标测清楚再优化才不会白忙活。",
		"哈哈我也打算今晚十一点前睡，希望不要再刷手机到凌晨。",
		"刚测了一下你提到的方法，延迟确实降了一大截。",
		"这个总结好扎实，期待下一篇压测对比！",
	}

	replyTemplates = []string{
		"对的，我这边实测也是索引顺序调整之后扫描行数少了很多。",
		"我中午去的时候排队大概十分钟，味道对得起价格。",
		"用的是 35mm 等效焦段，曝光稍微减了一点保高光。",
		"谢谢支持！后面跑完中型数据集我会把详细对比发出来。",
		"哈哈加油，今晚咱们一起按时关灯睡觉！",
		"是的，建议先用小规模数据验证正确性，再逐步放大压测。",
		"可以的，整理完笔记我把公开示例也贴出来。",
		"确实，WSL 内存有限，批量写入用流式分批稳很多。",
		"我也觉得傍晚六点半左右光线最好看。",
		"不客气，有问题随时评论区交流！",
	}

	// ---- 私信 ----
	strangerMessages = []string{
		"你好，请问你分享的学习资料在哪里可以找到？",
		"同学你好，看到你发的 Go 并发笔记写得特别清晰，方便请教一个问题吗？",
		"打扰一下，你昨天拍的操场晚霞特别好看，可以存下来当手机壁纸吗？",
		"你好！看你也在准备课程设计，想问下你用的压测脚本参数是怎么配的？",
		"同学你好，请问食堂二楼新开的那个窗口晚上几点收摊呀？",
		"hi，关注你很久了，想请教一下 PostgreSQL 慢查询排查有什么入门书推荐吗？",
		"你好，看到你在找周末一起去图书馆复习的搭子，不知道还缺人不？",
		"打扰啦，请问你分享的那篇缓存雪崩复盘还有后续更新吗？",
	}

	strangerReplies = []string{
		"你好！资料我都整理在主页置顶笔记里了，直接翻最新的那条动态就能看到。",
		"可以的呀，能被喜欢很开心，互关之后我可以把高清原图发给你。",
		"一般晚上七点半左右就卖得差不多了，建议六点前去选择多一些。",
		"欢迎交流！互关后我们可以直接把具体报错贴出来一起看看。",
	}

	mutualDialogues = [][]string{
		{
			"在吗？刚才看了你发的 Go 并发控制笔记，里面的 worker 池写法好清晰。",
			"在的！刚从图书馆回来，你是也在做类似的消息分发模块吗？",
			"对，之前直接无限开协程，并发一上来内存抖得很厉害。",
			"嗯嗯，加上限流队列和 context 超时控制以后会稳很多，我把基准数据也发你参考。",
			"太感谢了，今晚我改完跑一轮压测再给你看结果！",
			"好嘞，有问题随时发我，早点休息别熬太晚。",
		},
		{
			"今天下午去图书馆四楼吗？我大概两点过去。",
			"去的！我刚在食堂二楼吃完饭，待会儿顺路买两杯美式。",
			"帮我带一杯少冰无糖吧，待会儿转你，我去占靠窗有插座的位子。",
			"没问题，大概十五分钟后到四楼南区。",
			"收到，我已经在靠墙第二排坐下啦。",
		},
		{
			"周末天气预报说周六傍晚有火烧云，要不要一起去操场或者湖边拍照？",
			"好呀！我正好想试试新借来的定焦镜头。",
			"那咱们周六下午五点在南门集合？光线刚好开始变柔和。",
			"可以，我带个轻便三脚架，顺便可以拍一点蓝调时刻的延时。",
			"完美，那就这么说定啦！",
		},
		{
			"刚把中文造数脚本跑了一遍，UTF-8 字节长度差不多是英文的三倍左右。",
			"怪不得单行记录和缓存占用都会变化，确实得先留一份基准摘要。",
			"嗯，而且按小、中、大三档拆分之后，在 WSL 里验证方便多了。",
			"同意，先跑 1 千和 1 万规模把查询路径都验通，再上 10 万会踏实很多。",
		},
		{
			"食堂二楼新开的窗口你去吃了吗？听说番茄牛腩面不错。",
			"昨天中午刚去试过，汤底挺浓郁的，不过饭点排队有点长。",
			"那我今天十一点半下课直接冲，顺便尝尝他们家的铁板饭。",
			"哈哈去吧，吃完记得告诉我铁板饭值不值得点！",
		},
	}

	mediaImageCaptions = []string{
		"傍晚操场的晚霞，今天的天空特别漂亮，云层像被橘子汽水染过一样。",
		"午后教学楼走廊的斜射光影，顺手用相机记录下这片刻安静。",
		"雨后校园石板路与路灯倒影，刚下晚自习走在路上觉得特别治愈。",
		"周末去海边散步随手拍的日落，海风吹走了一周的疲惫。",
		"图书馆窗外的初夏绿意，写完课程设计抬头看一眼心情都变好了。",
		"校园林荫道的清晨薄雾，今天居然早起打卡成功了！",
		"自习室桌面日常：一杯冰美式、一本笔记和正在跑的基准测试。",
		"操场看台上的蓝调时刻，十分钟后夜幕就完全降临了。",
	}

	mediaVideoCaptions = []string{
		"傍晚操场晚霞延时小片段，云层变化真的太治愈了，建议横竖屏都看看。",
		"校园林荫道骑行随手录的短视频，微风配夕阳就是最好的解压方式。",
		"实验室窗外的一场阵雨和雨后放晴，记录今天的校园光影变化。",
		"周末海边浪花与日落余晖，放空两秒钟给自己充个电。",
	}
)

// Corpus 使用独立随机数流生成中文昵称、简介、帖子、评论与私信，保证与关注图随机源解耦。
type Corpus struct {
	r *rand.Rand
}

func newCorpus(seed uint64) *Corpus {
	return &Corpus{r: rand.New(rand.NewPCG(seed, 1))}
}

func (c *Corpus) pick(items []string) string {
	return items[c.r.IntN(len(items))]
}

// Nickname 生成贴近大学生与年轻用户社区的中文昵称。
func (c *Corpus) Nickname(userID int64) string {
	if userID >= 1 && int(userID) <= len(nickExact) {
		return nickExact[userID-1]
	}
	if c.r.IntN(10) == 0 {
		return c.pick(nickExact)
	}
	return c.pick(nickPrefixes) + c.pick(nickSuffixes)
}

// Bio 生成含中文昵称和角色特征的个人简介（严格 <= 160 字）。
func (c *Corpus) Bio(userID int64, role UserRole, probeCelebs int) string {
	nick := c.Nickname(userID)
	switch role {
	case RoleProbe:
		return truncateRunes(fmt.Sprintf("%s · 路径验证账号，固定关注 %d 位大 V 与少量普通活跃作者。", nick, probeCelebs), maxBioRunes)
	case RoleCelebrity:
		return truncateRunes(fmt.Sprintf("%s · %s", nick, c.pick(celebBios)), maxBioRunes)
	case RoleActive:
		return truncateRunes(fmt.Sprintf("%s · %s，%s", nick, c.pick(majors), c.pick(bioInterests)), maxBioRunes)
	default:
		// 约 15% 普通用户留空简介，贴近真实社区分布。
		if c.r.IntN(20) < 3 {
			return ""
		}
		if c.r.IntN(2) == 0 {
			return truncateRunes(fmt.Sprintf("%s · %s，%s", nick, c.pick(majors), c.pick(bioInterests)), maxBioRunes)
		}
		return truncateRunes(fmt.Sprintf("%s · %s", nick, c.pick(bioInterests)), maxBioRunes)
	}
}

// Post 生成主题、长度分层的中文帖子正文，同时回传主题与长度档位供统计。
func (c *Corpus) Post(role UserRole) (string, Topic, LengthTier) {
	topic := c.pickTopic(role)
	tier := c.pickLengthTier(role)
	body := c.composePost(topic, tier)
	return truncateRunes(body, maxPostRunes), topic, tier
}

func (c *Corpus) pickTopic(role UserRole) Topic {
	v := c.r.IntN(100)
	if role == RoleCelebrity {
		switch {
		case v < 40:
			return TopicTech
		case v < 65:
			return TopicPhoto
		case v < 85:
			return TopicDaily
		default:
			return TopicCampus
		}
	}
	switch {
	case v < 30:
		return TopicDaily
	case v < 60:
		return TopicTech
	case v < 80:
		return TopicCampus
	default:
		return TopicPhoto
	}
}

func (c *Corpus) pickLengthTier(role UserRole) LengthTier {
	v := c.r.IntN(100)
	if role == RoleCelebrity {
		switch {
		case v < 25:
			return LenShort
		case v < 65:
			return LenMedium
		default:
			return LenLong
		}
	}
	switch {
	case v < 35:
		return LenShort
	case v < 80:
		return LenMedium
	default:
		return LenLong
	}
}

func (c *Corpus) composePost(topic Topic, tier LengthTier) string {
	var shorts, details, closings []string
	switch topic {
	case TopicTech:
		shorts, details, closings = techShort, techDetails, techClosings
	case TopicCampus:
		shorts, details, closings = campusShort, campusDetails, campusClosings
	case TopicPhoto:
		shorts, details, closings = photoShort, photoDetails, photoClosings
	default:
		shorts, details, closings = dailyShort, dailyDetails, dailyClosings
	}

	s1 := c.pick(shorts)
	switch tier {
	case LenShort:
		return s1
	case LenMedium:
		if c.r.IntN(2) == 0 {
			return s1 + c.pick(details)
		}
		return s1 + c.pick(closings)
	default:
		d1 := c.pick(details)
		d2 := c.pick(details)
		if d2 == d1 {
			return s1 + d1 + c.pick(closings)
		}
		return s1 + d1 + d2 + c.pick(closings)
	}
}

// Comment 生成中文根评论；当 mentionHandle 非空时自然插入 @mention。
func (c *Corpus) Comment(mentionHandle string) string {
	base := c.pick(commentTemplates)
	if mentionHandle != "" {
		base = fmt.Sprintf("@%s %s", mentionHandle, base)
	}
	return truncateRunes(base, maxCommentRunes)
}

// Reply 生成中文二级回复；当 mentionHandle 非空时附带 @mention。
func (c *Corpus) Reply(mentionHandle string) string {
	base := c.pick(replyTemplates)
	if mentionHandle != "" {
		base = fmt.Sprintf("@%s %s", mentionHandle, base)
	}
	return truncateRunes(base, maxCommentRunes)
}

// StrangerMessage 返回陌生人首条消息及可选回复。
func (c *Corpus) StrangerMessage() (first, reply string) {
	return c.pick(strangerMessages), c.pick(strangerReplies)
}

// MutualDialogue 返回一组互关多轮中文私信对话。
func (c *Corpus) MutualDialogue() []string {
	return mutualDialogues[c.r.IntN(len(mutualDialogues))]
}

// MediaCaption 返回图片或视频帖的中文配文。
func (c *Corpus) MediaCaption(isVideo bool, idx int) string {
	if isVideo {
		return mediaVideoCaptions[idx%len(mediaVideoCaptions)]
	}
	return mediaImageCaptions[idx%len(mediaImageCaptions)]
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	n := 0
	for _, r := range s {
		if n >= maxRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
