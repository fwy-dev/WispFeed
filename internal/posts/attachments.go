package posts

import (
	"context"
	"strconv"

	"gorm.io/gorm"
)

// 公开附件信息不包含存储键和内部状态
type Attachment struct {
	MediaID   int64     `json:"media_id"`
	MediaType MediaType `json:"media_type"`
	Position  int       `json:"position"`
	SizeBytes int64     `json:"size_bytes"`
	URL       string    `json:"url"`
	CoverURL  string    `json:"cover_url,omitempty"`
}

func (m PostMedia) attachment() Attachment {
	a := Attachment{
		MediaID: m.ID, MediaType: m.MediaType, Position: m.Position, SizeBytes: m.SizeBytes,
		URL: "/media/" + strconv.FormatInt(m.ID, 10),
	}
	if m.CoverKey != nil {
		a.CoverURL = a.URL + "/cover"
	}
	if m.PlaybackKey != nil && m.PlaybackSizeBytes != nil {
		a.URL += "/playback"
		a.SizeBytes = *m.PlaybackSizeBytes
	}
	return a
}

// 发帖响应和作者主页共用的帖子结构
type Published struct {
	Post
	Attachments []Attachment `json:"media" gorm:"-"`
}

func (p Post) published() Published {
	media := make([]Attachment, len(p.Media))
	for i, m := range p.Media {
		media[i] = m.attachment()
	}
	return Published{Post: p, Attachments: media}
}

// 在同一数据库按页批量加载附件，排序和游标不受附件数量影响
func LoadAttachments(ctx context.Context, db *gorm.DB, ids []int64) (map[int64][]Attachment, error) {
	byPost := make(map[int64][]Attachment, len(ids))
	if len(ids) == 0 {
		return byPost, nil
	}
	for _, id := range ids {
		byPost[id] = []Attachment{}
	}
	var rows []PostMedia
	err := db.WithContext(ctx).Select("id", "post_id", "media_type", "position", "size_bytes", "cover_key", "playback_key", "playback_size_bytes").
		Where("post_id IN ? AND status = ?", ids, MediaReady).
		Order("post_id, position").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		id := *row.PostID // 查询条件已排除未绑定的附件
		byPost[id] = append(byPost[id], row.attachment())
	}
	return byPost, nil
}
