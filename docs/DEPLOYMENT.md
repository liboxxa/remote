# 部署设计

Phase 2 计划提供 Go 信令、PostgreSQL、独立 Coturn 和 HTTPS 接入的 Compose 配置。生产环境要求域名、TLS、持久化卷、健康检查、TURN 短期凭证、出网控制、会话限额及可观测性。配置和密钥通过部署环境注入。启用云资源或修改关键生产配置前取得授权。

部署现状见 [进度](PROGRESS.md)。
