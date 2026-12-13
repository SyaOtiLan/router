# Router 文档入口

本目录维护 Router 的架构事实、身份规则、业务领域、接口契约、客户端指南和运行维护手册。项目简介与本地快速开始见仓库根目录的 [README](../README.md)。

## 阅读路径

### 了解系统

1. [核心概念](architecture/核心概念.md)定义 Router 的关键对象和术语。
2. [系统架构](architecture/系统架构.md)说明组件边界、模型请求链路和部署形态。
3. [数据结构](architecture/数据结构.md)概览持久化模型和关键关联。
4. [无状态集群演进方案](architecture/无状态集群演进方案.md)记录目标拓扑、实施阶段与扩容验收条件。

### 开发和集成

- HTTP API 契约以 [router.openapi.yaml](openapi/router.openapi.yaml) 为准，接口分层及变更规则见 [API 开发规范](openapi/API开发规范.md) 和 [接口契约说明](openapi/接口契约说明.md)。
- 身份接入见 [钱包身份登录方案](identity/钱包身份登录方案.md)、[通行密钥登录方案](identity/通行密钥登录方案.md)和[用户账户自动注册](identity/用户账户自动注册.md)。
- 模型路由、端点、上游错误和候选切换见 [模型路由](business/模型路由/模型路由方案.md)及该目录下专题文档。
- Codex 的远端会话续接见 [Codex 跨设备会话续接技术方案](business/模型路由/Codex会话归档与跨设备恢复方案.md)（待评审）。
- 供应商、渠道和模型目录见 [模型渠道](business/模型渠道/供应商规范.md)及该目录下专题文档。
- 供应商目录更新见 [模型目录更新请求模板](business/模型渠道/模型目录更新请求模板.md)和[模型目录核验记录](business/模型渠道/模型目录核验记录/)。
- 分组与访问策略见 [访问控制](business/访问控制/分组规范.md)。
- 计费、套餐、支付和财务口径见 [商业计费](business/商业计费/财务产品说明.md)及该目录下专题文档。
- 开放供给见 [开放模型服务网关方案](business/开放供给/开放模型服务网关方案.md)。

### 部署和使用

- 部署、配置、运行和排障见 [部署运维](operations/部署手册.md)、[配置说明](operations/配置说明.md)、[问题排查](operations/问题排查.md)和[运营手册](operations/运营手册.md)。
- 客户端配置见 [客户端使用指导](clients/README.md)。
- 脚本维护约定见 [scripts-specification.md](operations/scripts-specification.md)。

## 目录职责

| 目录 | 职责 |
| --- | --- |
| `architecture/` | Router 核心概念、系统架构和数据结构 |
| `business/` | 模型路由、模型渠道、计费、访问控制和开放供给等 Router 业务领域 |
| `identity/` | 钱包身份登录、通行密钥登录和 Router 本地账户关联 |
| `openapi/` | OpenAPI 契约、接口说明和 API 开发规则 |
| `operations/` | 部署、配置、排障、运营和工程脚本规范 |
| `clients/` | 第三方模型客户端配置和使用方法 |

## 权威来源与状态

- 项目术语见 [核心概念](architecture/核心概念.md)，系统边界见[系统架构](architecture/系统架构.md)。
- API 路径、字段和响应契约以 [router.openapi.yaml](openapi/router.openapi.yaml) 为准。
- 运行配置以仓库的 `config.yaml.template` 为准，说明见[配置说明](operations/配置说明.md)。
- 业务规则以对应 `business/` 专题文档为准，身份规则以 `identity/` 专题文档为准。
- 文档中的代码路径相对于仓库根目录。当前实现、已确认待实施、待评审和历史内容应明确标注。

## 维护要求

1. API 变更同步更新 OpenAPI 契约。
2. 身份登录变化同步更新 `identity/` 文档。
3. 模型路由、供应商、渠道、计费或访问策略变化同步更新相应业务专题。
4. 文档新增、移动、重命名或删除时同步维护本索引、仓库 README 和所有引用。
5. 提交前检查 Markdown 格式、仓库内相对链接和文档中的代码路径。
