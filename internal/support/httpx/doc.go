// Package httpx 是抗风控 HTTP 传输底座，供 internal/pipeline/metadata 与 internal/pipeline/materializer 内部调用。
//
// 它统一封装代理池连接策略（启用代理时关闭 keep-alive 使每次请求建立新连接触发 IP 轮换）、
// 内置随机 User-Agent 池、请求超时、有界响应体读取上限与带抖动的指数退避重试。
package httpx
