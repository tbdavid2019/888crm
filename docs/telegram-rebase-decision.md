# Telegram PR #651 撿子集決策（里程碑 3，2026-12-15）

## Spike 方法
- `git fetch upstream pull/651/head`（head `4498cb4c`），merge-base `38deabcd`，
  落後現 main 448 commits；PR 全量 104 檔、+7,710/−294 行（52 新增、52 修改）。
- `git merge-tree --write-tree main pr651-spike` 量化衝突。
- 子集試編譯：把候選檔 checkout 到 main 的 detached worktree 跑 `go build`。

## 量化結果
- 全量 merge：**22 個衝突檔**，含核心共用檔 `internal/conversation/message.go`、
  `internal/inbox/inbox.go`、`internal/inbox/models/models.go`、`cmd/csat.go`、
  `cmd/messages.go`、`cmd/upgrade.go`、`cmd/users.go`、ReplyBox 三件套、
  NewInbox/EditInbox、`frontend/pnpm-lock.yaml` 等。
- 後端子集 `internal/telegram/` + `internal/inbox/channel/telegram/` 在現 main
  **直接編譯通過**（只依賴 attachment/image/conversation/models 等穩定介面）。
- cmd 層（telegram_webhook/contact/inbox/automation/sticker）與
  `internal/conversation/telegram.go` 編不過：缺 8 個 queries.sql 語句
  （UpdateTelegramMessage、GetTelegramConversation、RecordTelegramSend、
  SubmitTelegramRating、GetTelegramConversationTarget、GetTelegramReplyTarget、
  GetTelegramReplyUUID、GetTelegramAutoReplyState）、`stringutil.PlainTextToHTML`
  不存在、`QueueReply` 簽名已漂移、user 層缺 `SaveSharedContact`。

## 與 888crm 架構相容性
相容（可撿）：
- webhook secret token 驗證（`X-Telegram-Bot-Api-Secret-Token` 常數時間比對）✓
- `source_id` 命名空間 `telegram:{inbox}:{chat}:{message}` ✓（符合 channel:inbox:id）
- secret allowlist 概念（`ChannelSecretFields` 含 bot_token/secret_token）✓ 概念採納、實作自寫
- schema enum 加 `telegram` ✓

不相容 / 超出 MVP（不撿）：
- migration 走 upstream `migList`（`internal/migrations/v2.10.0.go`）✗
  fork 規定走獨立 `888crm_migrations` runner，改自寫 0003。
- CSAT 星級按鈕（`libredesk:csat:` callback、csat_message 設定）✗
  決策：新渠道 CSAT 預設關；啟用時走連結訊息，不撿評分按鈕。
- Business connection（business_message 等）、greeting/away/business-hours 自動回覆、
  automation、貼圖（lottie-web）、語音錄製（@breezystack/lamejs）、buttons editor、
  quoted reply、edited_message 同步 ✗ 皆完整版範圍，且拖入 2 個前端新依賴。
- 前端 52 個修改檔多數為上述功能觸點，衝突面大；MVP 只需 slim inbox form + icon。

## 決策：撿後端子集 + 自寫接線（go，非全量 rebase、非全自寫）
撿（原樣或小改，檔頭註明出處）：
- `internal/telegram/{client,message,entities,format,buttons,album}.go`
  （client 含 setWebhook/deleteWebhook/getMe/answerCallbackQuery/下載/重試/429 處理；
  小改：allowed_updates 收斂為 message+callback_query、移除 CSAT rating 按鈕、
  Inbound 移除 business 分支、加 SendPhotoURL 供卡片圖、加 SendChatAction typing）
不撿：`internal/telegram/business_hours.go`、channel 原版（Store 介面綁 CSAT，
改比照 WhatsApp SourceIDUpdater 自寫）、cmd/telegram_*.go 全組、
internal/conversation/telegram.go、全部前端功能件、v2.10.0 migration。

自寫：channel/telegram（含 cardmsg inline keyboard renderer）、
internal/conversation/telegram.go（prepare 層）、cmd/telegram_webhook.go +
telegram_ingester.go（比照 WhatsApp durable stream + per-sender lock）、
touchpoint checklist 全部共用檔小改、slim 前端 form/icon/i18n。

理由：全量 rebase 要解 22 衝突 + 移植完整版功能（估遠超半天止損、且與
persona 綁定/cardmsg/888crm_migrations 三處 fork 架構打架）；全自寫則重造
已驗證可編譯的 Bot API client（~990 行）。子集路線把風險封在自寫接線層，
與 WhatsApp 模式一致，未來 upstream 若合併 #651，internal/telegram 可整包比對同步。
