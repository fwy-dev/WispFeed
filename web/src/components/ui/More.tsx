type Pages = {
  hasNextPage: boolean
  isFetchingNextPage: boolean
  isFetchNextPageError: boolean
  fetchNextPage: () => unknown
}

// 翻页标记进入视口时自动加载下一页
export function More({ pages }: { pages: Pages }) {
  if (!pages.hasNextPage) {
    return (
      <p className="py-10 text-center text-sm text-mute">已经到底了</p>
    )
  }
  const idle = !pages.isFetchingNextPage && !pages.isFetchNextPageError
  return (
    <button
      ref={(el) => {
        if (!el || !idle) return
        const io = new IntersectionObserver(([entry]) => {
          if (entry.isIntersecting) pages.fetchNextPage()
        })
        io.observe(el)
        return () => io.disconnect()
      }}
      onClick={() => pages.fetchNextPage()}
      className="w-full py-6 text-sm text-mute hover:text-ink"
    >
      {pages.isFetchingNextPage ? '加载中…' : '加载更多'}
    </button>
  )
}
