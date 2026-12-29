package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/platform/replica"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type repository struct {
	db    *gorm.DB
	reads *replica.Reads
}

func NewRepository(db *gorm.DB, reads *replica.Reads) Repository {
	return &repository{db: db, reads: reads}
}

func (r *repository) Register(ctx context.Context, handle string, hash string) (int64, error) {
	user := User{Handle: handle, PasswordHash: hash}
	err := r.db.WithContext(ctx).Create(&user).Error
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return 0, ErrHandleTaken
	}
	return user.ID, err
}

func (r *repository) Credentials(ctx context.Context, handle string) (User, error) {
	var user User
	err := r.db.WithContext(ctx).Select("id", "handle", "password_hash", "status", "is_admin").Where("handle = ?", handle).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return User{}, ErrNotFound
	}
	return user, err
}

func (r *repository) CredentialsByID(ctx context.Context, id int64) (User, error) {
	var user User
	err := r.db.WithContext(ctx).Select("id", "handle", "password_hash", "status").Take(&user, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return User{}, ErrNotFound
	}
	return user, err
}

// 同事务更新密码哈希、撤销全部旧会话并写入当前设备的新刷新会话。
func (r *repository) ChangePassword(ctx context.Context, userID int64, passwordHash string, refreshHash [32]byte, now, refreshExpires time.Time) (Account, error) {
	var account Account
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&User{}).Where("id = ?", userID).Update("password_hash", passwordHash)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		if err := tx.Exec(
			"update user_sessions set revoked_at = greatest(?, created_at) where user_id = ? and revoked_at is null",
			now, userID,
		).Error; err != nil {
			return err
		}
		next := auth.Session{
			UserID:           userID,
			RefreshTokenHash: refreshHash[:],
			CreatedAt:        now,
			ExpiresAt:        refreshExpires,
		}
		if err := tx.Create(&next).Error; err != nil {
			return err
		}
		var user User
		if err := tx.Select("id", "handle", "bio", "avatar_key").Take(&user, userID).Error; err != nil {
			return err
		}
		account = accountFromUser(user)
		return nil
	})
	return account, err
}

func (r *repository) CreateSession(ctx context.Context, userID int64, hash [32]byte, createdAt, expiresAt time.Time) error {
	session := auth.Session{
		UserID:           userID,
		RefreshTokenHash: hash[:],
		CreatedAt:        createdAt,
		ExpiresAt:        expiresAt,
	}
	return r.db.WithContext(ctx).Create(&session).Error
}

// 在主库事务内锁定旧会话，校验有效期和账号状态后轮换新会话并顺延过期时间。
func (r *repository) RotateSession(ctx context.Context, oldHash, newHash [32]byte, now, newExpiresAt time.Time) (Account, error) {
	var account Account
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session auth.Session
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("refresh_token_hash = ?", oldHash[:]).
			Take(&session).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrInvalidRefreshToken
		}
		if err != nil {
			return err
		}
		if !session.ActiveAt(now) {
			return ErrInvalidRefreshToken
		}
		var user User
		err = tx.Select("id", "handle", "status").Take(&user, session.UserID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrInvalidRefreshToken
		}
		if err != nil {
			return err
		}
		if user.Status != Active {
			return ErrInvalidRefreshToken
		}
		if err := tx.Exec(
			"update user_sessions set revoked_at = greatest(?, created_at) where id = ?",
			now, session.ID,
		).Error; err != nil {
			return err
		}
		next := auth.Session{
			UserID:           user.ID,
			RefreshTokenHash: newHash[:],
			CreatedAt:        now,
			ExpiresAt:        newExpiresAt,
		}
		if err := tx.Create(&next).Error; err != nil {
			return err
		}
		account = Account{ID: user.ID, Handle: user.Handle}
		return nil
	})
	return account, err
}

func (r *repository) RevokeSession(ctx context.Context, hash [32]byte, now time.Time) error {
	return r.db.WithContext(ctx).Exec(
		"update user_sessions set revoked_at = greatest(?, created_at) where refresh_token_hash = ? and revoked_at is null",
		now, hash[:],
	).Error
}

func (r *repository) RevokeAllSessions(ctx context.Context, userID int64, now time.Time) error {
	return r.db.WithContext(ctx).Exec(
		"update user_sessions set revoked_at = greatest(?, created_at) where user_id = ? and revoked_at is null",
		now, userID,
	).Error
}

// 更新账号状态；封禁时在同一事务内撤销全部活跃会话。
func (r *repository) SetStatus(ctx context.Context, userID int64, status Status, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 将管理员保护与状态更新放在同一条语句中，避免并发提权后误封。
		res := tx.Model(&User{}).Where("id = ? AND NOT is_admin", userID).Update("status", status)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		if status == Banned {
			return tx.Exec(
				"update user_sessions set revoked_at = greatest(?, created_at) where user_id = ? and revoked_at is null",
				now, userID,
			).Error
		}
		return nil
	})
}

func (r *repository) ByHandle(ctx context.Context, handle string) (int64, error) {
	var user User
	err := r.db.WithContext(ctx).Select("id").Where("handle = ?", handle).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, ErrNotFound
	}
	return user.ID, err
}

// 始终从主库读取账号
func (r *repository) Account(ctx context.Context, id int64) (Account, error) {
	var user User
	err := r.db.WithContext(ctx).Select("id", "handle", "bio", "avatar_key", "is_admin").Take(&user, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Account{}, ErrNotFound
	}
	return accountFromUser(user), err
}

func accountFromUser(u User) Account {
	var avatarKey string
	if u.AvatarKey != nil {
		avatarKey = *u.AvatarKey
	}
	return Account{
		IsAdmin:   u.IsAdmin,
		Handle:    u.Handle,
		ID:        u.ID,
		Bio:       u.Bio,
		AvatarURL: AvatarURL(avatarKey),
	}
}

func (r *repository) UpdateProfile(ctx context.Context, id int64, handle, bio *string) (Account, error) {
	var updated Account
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{}
		if handle != nil {
			updates["handle"] = *handle
		}
		if bio != nil {
			updates["bio"] = *bio
		}
		res := tx.Model(&User{}).Where("id = ?", id).Updates(updates)
		if errors.Is(res.Error, gorm.ErrDuplicatedKey) {
			return ErrHandleTaken
		}
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		var user User
		if err := tx.Select("id", "handle", "bio", "avatar_key").Take(&user, id).Error; err != nil {
			return err
		}
		updated = accountFromUser(user)
		return nil
	})
	return updated, err
}

// 替换或清除头像时，在同一事务内把旧对象键入队异步删除，避免 MinIO 残留。
func (r *repository) SetAvatar(ctx context.Context, id int64, key *string) (Account, error) {
	var updated Account
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user User
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "handle", "bio", "avatar_key").
			Take(&user, id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var oldKey string
		if user.AvatarKey != nil {
			oldKey = *user.AvatarKey
		}
		if err := tx.Model(&User{}).Where("id = ?", id).Update("avatar_key", key).Error; err != nil {
			return err
		}
		if oldKey != "" && (key == nil || *key != oldKey) {
			if err := jobs.Enqueue(ctx, tx, "media.remove", map[string]any{"keys": []string{oldKey}}); err != nil {
				return err
			}
		}
		user.AvatarKey = key
		updated = accountFromUser(user)
		return nil
	})
	return updated, err
}

func (r *repository) HasAvatar(ctx context.Context, id int64, key string) (bool, error) {
	var exists bool
	err := r.reads.For(ctx, id).WithContext(ctx).Raw(
		"select exists(select 1 from users where id = ? and avatar_key = ?)",
		id, key,
	).Row().Scan(&exists)
	return exists, err
}

func (r *repository) Profile(ctx context.Context, me int64, handle string) (Profile, error) {
	var profile Profile
	// 公开资料会被所有读者共享，回填时从主库读取最新值。
	result := r.db.WithContext(ctx).Raw(`
        select u.id, u.handle, u.bio,
            case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
            u.created_at as joined, u.followers_count as followers,
            (select count(*) from follows where follower_id = u.id) as following,
            (select count(*) from posts where user_id = u.id) as posts,
            case when ? > 0 then exists (select 1 from follows where follower_id = ? and followee_id = u.id) else false end as followed_by_me
        from users u where u.handle = ?`, me, me, handle).Scan(&profile)
	if result.Error != nil {
		return Profile{}, result.Error
	}
	if result.RowsAffected == 0 {
		return Profile{}, ErrNotFound
	}
	return profile, nil
}

func (r *repository) IsFollowingHandle(ctx context.Context, viewer int64, handle string) (bool, error) {
	if viewer <= 0 {
		return false, nil
	}
	var followed bool
	err := r.reads.For(ctx, viewer).WithContext(ctx).Raw(`
		select exists (
			select 1
			from follows f
			join users u on u.id = f.followee_id
			where f.follower_id = ? and u.handle = ?
		)`, viewer, handle).Row().Scan(&followed)
	return followed, err
}

func (r *repository) Suggestions(ctx context.Context, me int64) ([]Suggestion, error) {
	list := []Suggestion{}
	err := r.reads.For(ctx, me).WithContext(ctx).Raw(`
		select u.handle,
		    case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
		    u.followers_count as followers
		from users u
		where u.status = 'active' and u.id <> ?
		  and not exists (
		      select 1 from follows f
		      where f.follower_id = ? and f.followee_id = u.id
		  )
		order by u.followers_count desc, u.id asc
		limit 3`, me, me).Scan(&list).Error
	return list, err
}

func (r *repository) Following(ctx context.Context, me int64, handle string, before int64, count int) ([]SocialUser, error) {
	db := r.reads.For(ctx, me).WithContext(ctx)
	var target int64
	res := db.Raw("select id from users where handle = ?", handle).Scan(&target)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrNotFound
	}
	rows := []SocialUser{}
	err := db.Raw(`
		select u.id, u.handle, u.bio,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			u.followers_count as followers,
			case when ? > 0 then exists (select 1 from follows where follower_id = ? and followee_id = u.id) else false end as followed_by_me
		from follows f
		join users u on u.id = f.followee_id
		where f.follower_id = ? and u.id < ?
		order by u.id desc
		limit ?`, me, me, target, before, count).Scan(&rows).Error
	return rows, err
}

func (r *repository) Followers(ctx context.Context, me int64, handle string, before int64, count int) ([]SocialUser, error) {
	db := r.reads.For(ctx, me).WithContext(ctx)
	var target int64
	res := db.Raw("select id from users where handle = ?", handle).Scan(&target)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrNotFound
	}
	rows := []SocialUser{}
	err := db.Raw(`
		select u.id, u.handle, u.bio,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			u.followers_count as followers,
			case when ? > 0 then exists (select 1 from follows where follower_id = ? and followee_id = u.id) else false end as followed_by_me
		from follows f
		join users u on u.id = f.follower_id
		where f.followee_id = ? and u.id < ?
		order by u.id desc
		limit ?`, me, me, target, before, count).Scan(&rows).Error
	return rows, err
}

// LockPair 串行化双方的关注变更和私信发送。单独执行锁语句，让后续
// READ COMMITTED 查询看到等待期间提交的变更。哈希冲突只会增加等待。
func LockPair(tx *gorm.DB, a, b int64) error {
	key := fmt.Sprintf("user-pair:%d:%d", min(a, b), max(a, b))
	return tx.Exec("select pg_advisory_xact_lock(hashtextextended(?, 0))", key).Error
}

func (r *repository) Follow(ctx context.Context, follower, followee int64) (bool, error) {
	var mutualChanged bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := LockPair(tx, follower, followee); err != nil {
			return err
		}
		err := tx.Raw(`
			with added as (
				insert into follows (follower_id, followee_id) values (?, ?)
				on conflict do nothing
				returning followee_id
			)
			update users set followers_count = followers_count + 1
			where id in (select followee_id from added)
			returning exists (
				select 1 from follows where follower_id=? and followee_id=?
			)`, follower, followee, followee, follower).Row().Scan(&mutualChanged)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return jobs.Enqueue(ctx, tx, "follow", map[string]int64{
			"follower": follower,
			"followee": followee,
		})
	})
	return mutualChanged, err
}

func (r *repository) Unfollow(ctx context.Context, follower, followee int64) (int, bool, error) {
	var remaining int
	var mutualChanged bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := LockPair(tx, follower, followee); err != nil {
			return err
		}
		err := tx.Raw(`
			with removed as (
				delete from follows where follower_id = ? and followee_id = ?
				returning followee_id
			)
			update users set followers_count = followers_count - 1
			where id in (select followee_id from removed)
			returning followers_count, exists (
				select 1 from follows where follower_id=? and followee_id=?
			)`, follower, followee, followee, follower).Row().Scan(&remaining, &mutualChanged)
		if errors.Is(err, sql.ErrNoRows) {
			remaining = -1
			return nil
		}
		return err
	})
	return remaining, mutualChanged, err
}
