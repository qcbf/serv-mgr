# AGENTS.md

## 本地打包

每次完成本项目的开发或修复后，交付前都要运行 `npm run build:linux`，在 `dist/` 生成 Linux amd64 更新包和 SHA-256 校验文件。

## GitHub 发版

日常开发和修复在本地进行，最多编译本地 Release 包。只有用户在当前任务明确要求发版时，才可发布新的 GitHub 版本或执行触发发布的推送、打标签等操作。一次发版指令仅授权当次发布，后续修复需要用户再次明确要求发版。

收到本次「发布」指令后，完成本地打包和测试，确认 `VERSION` 是新版本号，将本次发版内容提交并推送到 `main`。手动触发 GitHub Actions 的 `Publish release` 工作流，可用 `gh workflow run release.yml --ref main`。等待工作流完成，确认 `v<VERSION>` 标记为 Latest，同时提供 `serv-mgr`、`serv-mgr-linux-amd64.zip` 及两者的 SHA-256 文件。
