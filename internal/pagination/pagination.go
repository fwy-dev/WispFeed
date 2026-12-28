// 统一帖子、首页和通知的游标分页规则
package pagination

import "math"

// 游标本身不包含在结果中，零值表示第一页
type Query struct {
	Cursor int64
	Limit  int
}

// 计算倒序查询边界，多取一行判断是否还有下一页
func (q Query) Bounds() (before int64, count int) {
	before = q.Cursor
	if before == 0 {
		before = math.MaxInt64
	}
	return before, q.size() + 1
}

// 计算正序查询边界，零值表示从最早一条开始
func (q Query) AfterBounds() (after int64, count int) {
	return q.Cursor, q.size() + 1
}

func (q Query) size() int {
	if q.Limit < 1 {
		return 20
	}
	return min(q.Limit, 100)
}

// 移除多取的一行，下一页从当前页最后一项之后开始
func Split[T any](q Query, rows []T, id func(T) int64) ([]T, *int64) {
	if rows == nil {
		return []T{}, nil
	}
	limit := q.size()
	if len(rows) <= limit {
		return rows, nil
	}
	cursor := id(rows[limit-1])
	return rows[:limit], &cursor
}
