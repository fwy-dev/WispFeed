// auth 包负责密码处理和登录会话。
package auth

import (
	"errors"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const passwordCost = 12

var ErrPasswordTooLong = bcrypt.ErrPasswordTooLong
var ErrEmptyPassword = errors.New("password cannot be blank")

func validatePassword(password string) error {
	if len(password) > 72 {
		return ErrPasswordTooLong
	}
	if strings.TrimSpace(password) == "" {
		return ErrEmptyPassword
	}
	return nil
}

// HashPassword 保留密码两端的空格。每次生成哈希时，bcrypt 都会生成独立的盐。
func HashPassword(password string) (string, error) {
	if err := validatePassword(password); err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// CheckPassword 拒绝超长输入，避免相同前缀被当成同一个密码。长度按 UTF-8 字节计算。
func CheckPassword(hash, password string) bool {
	if hash == "" || validatePassword(password) != nil {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
