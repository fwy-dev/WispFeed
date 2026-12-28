import { useEffect, useRef } from 'react'
import { getSession, type Post } from '../../lib/api'
import { kindOf, record } from './history'

// 只观察正文和附件，长卡片以可用视口高度为上限。弹层打开时停止累计。
export function useReading(post: Post) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = ref.current
    if (!el || typeof IntersectionObserver === 'undefined') return
    let timer: number | undefined
    let elapsed = 0
    let exposed = false
    let read = false
    let last = 0
    const owner = getSession()?.handle
    function stop() {
      window.clearInterval(timer)
      timer = undefined
      last = 0
    }
    function tick() {
      const now = performance.now()
      if (
        document.hidden ||
        document.querySelector('dialog[open]') ||
        getSession()?.handle !== owner
      ) {
        last = 0
        return
      }
      if (last) elapsed += Math.min(500, now - last)
      last = now
      if (!exposed && elapsed >= 500) {
        record(post, 'exposed')
        exposed = true
        if (kindOf(post) === 'video') stop()
      }
      if (kindOf(post) === 'text') {
        if (!read && elapsed >= 2000) {
          record(post, 'read')
          read = true
        }
        if (elapsed >= 5000) {
          record(post, 'deep')
          stop()
        }
      }
    }
    const observer = new IntersectionObserver(
      ([entry]) => {
        const minHeight =
          Math.min(
            entry.boundingClientRect.height,
            window.innerHeight,
          ) / 2
        if (
          !entry.isIntersecting ||
          entry.intersectionRect.height < minHeight
        ) {
          stop()
          return
        }
        if (
          timer === undefined &&
          !(exposed && kindOf(post) === 'video') &&
          elapsed < 5000
        ) {
          tick()
          timer = window.setInterval(tick, 250)
        }
      },
      { threshold: Array.from({ length: 21 }, (_, i) => i / 20) },
    )
    observer.observe(el)
    return () => {
      observer.disconnect()
      stop()
    }
  }, [post])
  return ref
}

// 合并播放区间。循环、倒回和拖动到片尾都不会额外增加覆盖时长。
export function coverage() {
  let ranges: number[][] = []
  return (from: number, to: number) => {
    const merged: number[][] = []
    if (to > from) ranges.push([from, to])
    for (const range of ranges.sort((a, b) => a[0] - b[0])) {
      const last = merged.at(-1)
      if (last && range[0] <= last[1])
        last[1] = Math.max(last[1], range[1])
      else merged.push(range)
    }
    ranges = merged
    return ranges.reduce((n, [a, b]) => n + b - a, 0)
  }
}

export function useViewing(
  post: Post,
  mediaId: number,
  active: boolean,
  fromFeed: boolean,
) {
  const video = useRef<HTMLVideoElement>(null)
  const measure = useRef(coverage())
  useEffect(() => {
    measure.current = coverage()
  }, [mediaId])
  useEffect(() => {
    if (!video.current || !active) return
    const el = video.current
    const owner = getSession()?.handle
    let watched = false
    let deep = false
    let mark = el.currentTime
    let at = performance.now()
    let playing = !el.paused && !el.seeking
    function start() {
      mark = el.currentTime
      at = performance.now()
      playing = !document.hidden && !el.paused && !el.seeking
    }
    function stop() {
      playing = false
    }
    function sample() {
      if (
        !playing ||
        el.paused ||
        el.seeking ||
        document.hidden ||
        getSession()?.handle !== owner
      )
        return
      const end = el.currentTime
      const elapsed = (performance.now() - at) / 1000
      const delta = end - mark
      if (delta > 0 && delta <= elapsed * el.playbackRate + 0.15) {
        const seconds = measure.current(mark, end)
        const duration = el.duration > 0 ? el.duration : Infinity
        if (!watched && seconds >= Math.min(2, duration / 2)) {
          record(post, 'watched')
          watched = true
        }
        if (
          fromFeed &&
          !deep &&
          seconds >= Math.min(15, duration * 0.8)
        ) {
          record(post, 'deep')
          deep = true
        }
      }
      start()
    }
    const events = {
      playing: start,
      waiting: stop,
      seeking: stop,
      seeked: start,
      pause: stop,
      timeupdate: sample,
    }
    for (const [type, fn] of Object.entries(events))
      el.addEventListener(type, fn)
    document.addEventListener('visibilitychange', start)
    return () => {
      for (const [type, fn] of Object.entries(events))
        el.removeEventListener(type, fn)
      document.removeEventListener('visibilitychange', start)
    }
  }, [post, mediaId, active, fromFeed])
  return video
}
