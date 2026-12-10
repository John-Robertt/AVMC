// Package metadata 是核心主线第 4 棒：作品元数据供给。
//
// 它接收作品编号、首选站点链（provider_chain）与缓存读写权限（read_only / read_write），
// 在模块内部闭环处理本地快照缓存查询（support/cachestore）、多站点按序降级请求（support/httpx）、HTML 页面解析与缓存写回，
// 对外交付标准化的作品元数据（WorkMetadata）、附带下载请求头数据的远程图片描述符以及完整的站点尝试链路（[]ProviderAttempt）。
package metadata
