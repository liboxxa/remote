# 开发协作

从 `main` 创建 `feature/`、`fix/`、`perf/`、`docs/` 等短分支。提交前检查 `git status`、`git diff --check` 和实际变更，运行受影响的构建和测试。提交采用 Conventional Commits，类型用英文，说明用中文，例如 `feat(windows): 验证 DXGI 桌面采集`。

在提交说明中记录测试条件和结果。请用示例地址和合成数据复现问题，提交前检查差异，移除凭证、个人数据、真实部署配置、调试录像和构建产物。安全问题请按[安全策略](SECURITY.md)私下报告。
