package auth

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestPassword(t *testing.T) {
	const password = " 有空格的密码 "
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if cost, err := bcrypt.Cost([]byte(hash)); err != nil || cost != 12 {
		t.Fatalf("bcrypt cost = %d, err = %v", cost, err)
	}
	second, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if second == hash {
		t.Fatal("同一个密码两次生成的哈希相同")
	}
	if !CheckPassword(hash, password) || CheckPassword(hash, strings.TrimSpace(password)) {
		t.Fatal("校验应保留首尾空格")
	}
	if CheckPassword("", password) || CheckPassword("broken", password) {
		t.Fatal("接受了缺失或损坏的哈希")
	}
}

func TestPasswordLimits(t *testing.T) {
	password := strings.Repeat("密", 24)
	hash, err := HashPassword(password)
	if err != nil || !CheckPassword(hash, password) {
		t.Fatalf("72 字节密码校验失败: %v", err)
	}
	for _, tc := range []struct {
		password string
		want     error
	}{
		{"", ErrEmptyPassword},
		{" \t\n", ErrEmptyPassword},
		{password + "x", bcrypt.ErrPasswordTooLong},
	} {
		if got, err := HashPassword(tc.password); got != "" || !errors.Is(err, tc.want) {
			t.Errorf("长度 %d，得到 %v，预期 %v", len(tc.password), err, tc.want)
		}
		if CheckPassword(hash, tc.password) {
			t.Error("接受了非法密码")
		}
	}
}
