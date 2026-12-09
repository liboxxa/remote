# 开发协作

从 `main` 创建 `feature/`、`fix/`、`perf/`、`docs/` 等短分支。提交前检查 `git status`、`git diff --check` 和实际变更，运行受影响的构建和测试。提交采用 Conventional Commits，类型用英文，说明用中文，例如 `feat(windows): 验证 DXGI 桌面采集`。

记录测试条件和结果。保留用户现有变更和 Git 历史。使用已授权的私有远端，禁止提交凭证、个人数据、调试录像和构建产物。
