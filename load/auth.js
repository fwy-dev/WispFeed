// 所有虚拟用户共享测试令牌，签名密钥不进入 k6 容器。
import { SharedArray } from 'k6/data';

const tokens = new SharedArray('seed access tokens', () => JSON.parse(open('./tokens.json')));
export function bearer(id) {
  const token = tokens[id - 1];
  if (!token) throw new Error(`Missing seed account ${id}`);
  return `Bearer ${token}`;
}
