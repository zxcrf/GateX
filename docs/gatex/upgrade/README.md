# 升级文档（每次发版必写）

每发布一个 GateX K8s 版本（GitHub Release `gatex-<sha9>`，由 `.github/workflows/k8s-release.yml` 发布），都要写一份**从上一个 Release 升级到这个 Release** 的文档，交给现场。发布流水线会检查这一点：main 上没有这份文档，Release 就发不出去。

发布包里的 `README.md` 是通用说明，`RELEASE-NOTES.md` 是自动生成的提交列表，两者都替代不了升级文档：现场要知道的是"这一版我要做什么、会变什么、出了问题怎么退回去"。

## 放在哪、叫什么

- 目录：`docs/gatex/upgrade/`
- 文件名：`UPGRADE-<上一版>-to-<本版>.md`，版本号都写 9 位短 sha，例如 `UPGRADE-bcb813c0d-to-9ccd079f1.md`。
- **上一版**指本版之前最近一次发布的 Release，也就是 CI 做升级测试时先装的那一版：

  ```sh
  bash deploy/k8s/ci/prev-release.sh <本版完整 sha>     # 打印 "<上一版 tag> <上一版 sha>"
  ```

  流水线只认"上一版 → 本版"这一份。现场实际在跑的版本不是上一版时（比如手工打的包），再另写一份 `UPGRADE-<现场版本>-to-<本版>.md`，并在文档开头写明。
- 文档放在 main 上，不放在被发布的那个提交里（文件名里有这个提交的 sha，提交之前还不知道）。
- 现场跳过中间版本直接升级时，`upgrade.sh` 会把中间的迁移按顺序补上，但中间每一份升级文档里"现场要做的事"和"回退"都要看一遍。

## 发版流程

1. 选定要发布的提交，推 tag `gatex-<sha9>`；或者在 Actions → K8s Release 里手动运行并勾选 publish。本版的 9 位 sha 这时就定下来了。
2. 流水线先构建镜像，在 kind 上做安装和升级测试。如果 main 上还没有升级文档，plan 阶段会给出警告，运行摘要里写着要写哪个文件。
3. 写 `docs/gatex/upgrade/UPGRADE-<上一版>-to-<本版>.md`，通过 PR 合进 main。写的时候用这次运行产出的发布包（构建产物 `bundle-amd64`）核对，见下文。
4. 在这次运行上点 **Re-run failed jobs**，只会重跑 publish。publish 从 main 取这份文档，作为附件 `UPGRADE.md` 和发布包一起传到 Release 上，并在 Release 说明里加一段指向它的话，不用再手动上传。

- main 上没有这份文档时 publish 会失败，Release 不发布，错误信息里写明了缺哪个文件。
- 也可以在推 tag 之前就把文档写好合进 main：只要定了发布哪个提交，文件名就定了，publish 会直接通过。
- 构建产物只保留 14 天。过期之后要重新运行整个流水线，不能只重跑 publish。

## 写什么

以 [`UPGRADE-bcb813c0d-to-9ccd079f1.md`](UPGRADE-bcb813c0d-to-9ccd079f1.md) 为样例，按下面的顺序写：

1. **标题和适用范围**：`# GateX 升级文档：<上一版> → <本版>`，再写清集群、命名空间、Release 名和发布包文件名。
2. **现场要做的事**：编号列出。本版有要在现场打开的开关或新配置时，写出 `upgrade.env` 里要加的那一行。不需要额外操作时，写明"只升级，`upgrade.env` 不用改"。
3. **上传镜像**：用本版的镜像名和 tag。
4. **升级**：贴出 `DRY_RUN=1 ./upgrade.sh` 预期列出的 `== Changes`。`upgrade.sh` 不检查、需要现场手动确认的事，给出命令和预期输出。升级耗时照 `== Changes` 里 `rolling update` 一行写：旧 Pod 会等进行中的请求（包括流式）结束再退出，每个 Pod 最长多等 11 分钟（见发布包 README「滚动升级时的停机」）；不要写"升级会打断流式请求"，也不要写"服务完全不受影响"。
5. **行为变化**：现场感觉得到的变化，比如地址、默认值、返回码、菜单位置变了；要不要改反向代理或客户端。
6. **数据库迁移**：照抄发布包 `RELEASE-NOTES.md` 里"新增的数据库迁移"，没有就写"无"。说明旧版本能不能直接跑在迁移后的库上。
7. **回退**：`rollout undo` 之后哪些功能会消失，回退前要先做什么（比如先把调用方切回旧地址）。备份恢复命令里写上一版的镜像名。
8. **本次新增功能**：从 `RELEASE-NOTES.md` 的"合入的改动"整理，用现场看得懂的话写，不要直接贴提交标题。纯 CI、测试、文档的改动不写。
9. **没验证过的地方**：只在模拟环境测过的功能、CI 没覆盖到的升级路径、还要和客户确认的事项，都写出来。

## 不能写进去的

仓库是公开的。文档里不写客户的内网 IP、端口、域名、账号、密码和 Key。需要时用 `<IP:端口>` 这样的占位符，具体值单独发给现场。

## 写完怎么核对

这时 Release 还没发布，发布包在这次流水线运行的构建产物里：

```sh
gh run download <运行 id> --repo zxcrf/gatex -n bundle-amd64
tar -xzf gatex-k8s-<本版>-amd64.tar.gz
```

- `upgrade.env.example` 里的默认镜像、`upgrade.sh` 里的 `MIGRATIONS`、`RELEASE-NOTES.md` 里的迁移列表，要和文档一致。
- 文档里提到的命令、配置键、页面和菜单名，都要能在本版的代码里查到。
- 文档里没有内网地址和密钥：

  ```sh
  grep -nE '([0-9]{1,3}\.){3}[0-9]{1,3}|sk-[A-Za-z0-9]' docs/gatex/upgrade/UPGRADE-<上一版>-to-<本版>.md
  ```

在 Claude Code 云端会话里，`gh release`、`gh run` 等子命令可能走 GraphQL，用不了，改用 REST：

```sh
gh api repos/zxcrf/gatex/actions/runs/<运行 id>/artifacts --jq '.artifacts[] | {id, name}'
gh api repos/zxcrf/gatex/actions/artifacts/<构建产物 id>/zip > bundle.zip        # 解压后是发布包
gh api -X POST repos/zxcrf/gatex/actions/runs/<运行 id>/rerun-failed-jobs        # 文档合进 main 之后
```
