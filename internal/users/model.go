package users

type Status string

const (
	Active Status = "active"
	Banned Status = "banned"
)

// User 只映射账号相关字段，密码摘要与内部存储键不参与 JSON 序列化。
type User struct {
	ID           int64
	Handle       string
	PasswordHash string  `json:"-"`
	IsAdmin      bool    `json:"-"`
	Status       Status  `gorm:"default:active"`
	Bio          string  `gorm:"default:''"`
	AvatarKey    *string `json:"-"`
}

// AvatarURL 将内部 MinIO 对象键（avatars/<uid>/<file>）转换为同源公开路径 /avatars/<uid>/<file>。
func AvatarURL(key string) string {
	if key == "" {
		return ""
	}
	return "/" + key
}
