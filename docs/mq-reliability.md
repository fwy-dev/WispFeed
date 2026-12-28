# Outbox 的交付边界

## 默认演示只需要数据库队列

发布、点赞、评论、关注时，各自的业务事务同时写入 `jobs`。如果入队失败，业务写入跟着回滚。一个 Worker 就能完成分发、通知、视频处理和对象回收。把外部队列放到异常演示里，主流程更容易复现。

[Worker](../internal/jobs/jobs.go)用 `FOR UPDATE SKIP LOCKED` 领取到期任务，标为 `running` 后释放行锁。执行失败带抖动退避，达到 5 次后转为 `dead`。超时扫描会重新开放领取，成功删除和失败回写都要匹配 `id、status、attempts、claimed_at`。这能防止迟到的旧 Worker 结算别人的任务，业务副作用仍可能重复。

## 启用 RabbitMQ 后多了什么

[启动入口](../cmd/worker/main.go)读取 `RABBITMQ_URL`。启动连接失败时，本进程继续跑本地任务，恢复 MQ 后需要重启 Worker 才切回。已经进入 MQ 模式的进程会尝试重连。

| jobs.kind | feed.events 路由键 | 持久队列 |
|---|---|---|
| fanout | feed.fanout | feed.fanout.q |
| like | notify.like | notify.like.q |
| comment | notify.comment | notify.comment.q |
| follow | notify.follow | notify.follow.q |

[Relay](../internal/jobs/relay.go)和本地处理共享同一套任务循环。投递时使用 `outbox:<kind>:<id>` 标识事件。未路由的任务类型直接在本地执行。

1. [发布端](../internal/platform/mq/rabbitmq.go)同时使用持久消息、`mandatory` 和逐条 Publisher Confirm。没有匹配队列时交换机会退回消息，即使收到 ACK 也要走本地处理。确认等待预算为 250 ms，连接建立、锁等待和写入还要另算。
2. 投递成功后删除任务。投递失败时同一轮执行本地处理器，本地也失败才进入数据库重试。确认超时后丢弃该发布通道，隔离迟到的返回消息。
3. 消费失败时，按 `x-retry-count` 延迟重投。确认重试副本成功才 ACK 原消息，重投失败则将原消息放回队列。默认重试 3 次，耗尽后通过 `feed.dlx` 路由到 `feed.dlq`。这条重试路径与数据库的 5 次领取上限相互独立。

## 三个面试追问

**收到了 ACK，为什么还检查 Return？** 交换机接收与成功路由是两个条件。首次启动时绑定可能尚未完成。`TestPublishRejectsUnroutableMessage` 用一个没有绑定的路由键复现旧问题。

**进程在处理一半时崩溃呢？** 消费者先在事务中插入 `(consumer, event_id)`，并发重复投递在唯一约束处等待。业务返回成功后才提交这个标记。失败或连接中断会回滚标记。处理器自己的事务、Redis 写入与标记提交之间仍有窗口，确认超时也可能同时触发本地处理和 MQ 消费。

最终去重依赖业务约束。ZSET 用相同帖子 ID 覆写，关注和评论靠唯一索引，点赞通知由 `notification_like_actors` 限制同一人对同帖只计一次。实时提示可以重复。不要承诺所有副作用恰好执行一次。

**取消赞先到怎么办？** 当前 HTTP 点赞同步更新 `likes`，打入队列的是通知任务。[ApplyOrderedEvent](../internal/likes/order.go)演示用单调序号和条件更新拒绝迟到事件，仅有独立测试。若未来接入，必须先定义序号生成方以及跨设备操作顺序。

## 怎么验证

```bash
# 临时 Broker 使用独立端口，可与演示环境同时运行
(
  set -eu
  export RABBITMQ_DEFAULT_PASS=$(openssl rand -hex 24)
  mq=$(docker run -d --rm -e RABBITMQ_DEFAULT_USER=wispfeed -e RABBITMQ_DEFAULT_PASS -p 127.0.0.1:25673:5672 rabbitmq:3.13-management-alpine)
  trap 'docker stop "$mq" >/dev/null' EXIT
  for i in $(seq 1 30); do
    if docker logs "$mq" 2>&1 | grep -qi "server startup complete"; then break; fi
    if [ "$i" = 30 ]; then exit 1; fi
    sleep 1
  done
  TEST_RABBITMQ_URL=amqp://wispfeed:$RABBITMQ_DEFAULT_PASS@127.0.0.1:25673/ go test -race -count=1 -v ./internal/platform/mq
)
```

未设置 `TEST_RABBITMQ_URL` 时跳过真实 Broker 测试。指定后连不上会失败。测试只确认自己生成的死信，避免清空共享队列。用 `make jobs` 和 `make dead` 查看数据库待办，RabbitMQ 的死信单独看 `feed.dlq`。Worker 指标中，`feed_outbox_relayed_total` 表示确认转发，`feed_outbox_mq_fallbacks_total` 表示运行时改为本地执行，`feed_mq_dlq_total` 表示拒绝并请求死信路由的次数。
