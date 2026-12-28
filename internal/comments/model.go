package comments

import "time"

// Comment 映射 comments 表，根评论 root_id 为 nil，回复归属到其根评论下。
type Comment struct {
	ID            int64
	PostID        int64
	UserID        int64
	RootID        *int64
	ParentID      *int64
	ReplyToUserID *int64
	Body          string
	ReplyCount    int
	CreatedAt     time.Time `gorm:"default:now();autoCreateTime:false"`
}

// Item 对外展示评论或回复内容、作者、被回复人及当前用户的删除权限。
type Item struct {
	ID         int64     `json:"id"`
	PostID     int64     `json:"post_id"`
	RootID     *int64    `json:"root_id,omitempty"`
	ParentID   *int64    `json:"parent_id,omitempty"`
	ReplyTo    string    `json:"reply_to,omitempty"`
	Handle     string    `json:"handle"`
	AvatarURL  string    `json:"avatar_url,omitempty"`
	Body       string    `json:"body"`
	ReplyCount int       `json:"reply_count"`
	CanDelete  bool      `json:"can_delete"`
	CreatedAt  time.Time `json:"created_at"`
}

// Page 为评论或回复分页结果，末页游标为空。
type Page struct {
	NextCursor *int64 `json:"next_cursor"`
	Comments   []Item `json:"comments"`
}
