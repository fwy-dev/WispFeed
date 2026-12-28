package posts

import "time"

// 正文可为空，存储键不对外序列化
type Post struct {
	ID        int64       `json:"id"`
	UserID    int64       `json:"user_id"`
	Body      string      `json:"body"`
	CreatedAt time.Time   `json:"created_at" gorm:"default:now();autoCreateTime:false"`
	Media     []PostMedia `json:"-" gorm:"foreignKey:PostID;references:ID"`
}

type MediaType string
type MediaStatus string

const (
	MediaImage MediaType = "image"
	MediaVideo MediaType = "video"

	MediaPending    MediaStatus = "pending"
	MediaProcessing MediaStatus = "processing"
	MediaReady      MediaStatus = "ready"
	MediaFailed     MediaStatus = "failed"
)

// 附件在发布前没有帖子 ID，创建时间记录上传时刻
type PostMedia struct {
	ID                int64
	UserID            int64
	PostID            *int64
	MediaType         MediaType
	ObjectKey         string  `json:"-"`
	CoverKey          *string `json:"-"`
	PlaybackKey       *string `json:"-"`
	PlaybackSizeBytes *int64  `json:"-"`
	Position          int
	SizeBytes         int64
	Status            MediaStatus `gorm:"default:pending"`
	CreatedAt         time.Time   `gorm:"default:now();autoCreateTime:false"`
}

func (PostMedia) TableName() string { return "post_media" }
