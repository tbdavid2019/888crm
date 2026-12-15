# 888crm 計畫

日期：2026-12-15
基準：fork 自 [abhinavxd/libredesk](https://github.com/abhinavxd/libredesk) main @ `554b77b`。感謝原作者 abhinavxd 與 LibreDesk 專案提供完整的開源地基（inbox、渠道 plugin 架構、ai_assistants 多 persona 系統）；888crm 只在其上加渠道與綁定，不重造核心。

## 已定決策

1. **自用，依 AGPL-3.0 公開**原始碼。
2. **LINE 可以付費**：AI 回覆趕 reply token 1 分鐘窗（免費），真人超時走 push（計額度），不為省額度做體驗妥協；記錄 reply/push 比例與 AI 超時率作為選方案依據。先輕用量免費方案實測，再決定中/高用量（中用量 3,000 則/月不能加購，是斷崖）。
3. **LINE 群組/room 不納入**，只做 1 對 1。
4. **站在前人地基上**：Telegram 優先撿維護者 PR #651 rebase，半天為止損點；衝突不可控才退回自寫 MVP（+2 人日 contingency）。
5. **新增 FB Messenger channel**（自寫；與 WhatsApp 同屬 Meta Graph API，抄其模式）。
6. **新增 LINE Flex Message**，並做**通用卡片抽象 model**：persona/客服送一次卡片，各渠道 render（LINE Flex、Messenger generic template、Telegram inline keyboard、WhatsApp interactive）。只抽象交集（標題/圖/按鈕/文字/fallback），平台特有格式（如華麗 Flex）允許原生 JSON 範本繞過抽象，兩條路並存。

## 範圍

- MVP：persona inbox 綁定、Telegram、LINE OA 1 對 1 + Flex、Messenger、通用卡片 model；文字+卡片+AI 自動回覆+轉真人。
- 完整版：媒體/貼圖/位置、IG DM、知識庫範圍、per-assistant 模型覆寫、自動回覆控制、WhatsApp interactive renderer、範本管理 UI、報表（渠道量、AI 解決率、LINE push 成本）。
- 不做：LINE 群組/room、Flex 視覺編輯器（用 LINE 官方 Simulator 匯出 JSON 存範本）。

## 工時（一人，熟悉 Go/Vue，人日）

### MVP：24–36 人日（5–7 週）

| 範圍 | 人日 | 備註 |
|---|---|---|
| Per-inbox persona 綁定 | 2–3 | ai_assistants 已存在，缺綁定+自動指派 |
| Telegram（撿 #651 子集，含半天 rebase spike） | 3–5 | spike 失敗退自寫 +2 |
| LINE OA 1 對 1 | 6–8 | 群組排除 |
| 通用卡片抽象 + LINE Flex renderer + AI send_card tool | 3–4.5 | 抽象 2–3 + Flex renderer 1–1.5 |
| FB Messenger channel + generic template renderer | 5.5–9 | channel 5–8 + renderer 0.5–1；不含審核等待 |
| 整合、QA、部署、文件 | 4–6 | 四邊 webhook 實測與 buffer |

### 完整版：40–61 人日（8–12 週）

Telegram 全量 5–8、LINE 媒體等 10–14、Messenger 媒體/IG DM 8–12、persona 完整 6–10、卡片系統完整 6–9、整合/報表 5–8。

## 順序與里程碑

關鍵路徑是 **Meta App Review 等待**（數天至數週、不可控）：Messenger 盡早到可 demo 狀態送審，等待期平行做 LINE。Telegram rebase 是第二不確定點，半天止損。

### 里程碑 0：帳號與送審準備（0.5–1 人日，日曆第 1 週啟動）
建 FB App、粉專綁 Business Manager、隱私政策公開 URL、申請 LINE OA + Messaging API channel（先輕用量）、BotFather 建 Telegram bot、確認公開 HTTPS domain。
驗收：四邊帳號/憑證就緒，webhook URL 可達（echo endpoint 驗證註冊流程）。

### 里程碑 1：Persona 綁定 + 卡片 model 定義（2.5–3.5 人日）
inbox→assistant 綁定 + 自動指派；定通用 card model 與 renderer 介面（只定 model/meta 格式，不寫 renderer）。
驗收：livechat/WhatsApp 兩 inbox 綁不同 persona，自動指派、各自語氣回覆、轉真人正常；card model 文件與範例 JSON 凍結。
對應 OpenSpec change：`persona-inbox-binding`、`card-message-model`。

### 里程碑 2：Telegram rebase spike + 子集上線（3–5 人日）
半天止損：試 rebase #651，衝突可控（估 1 天內可解）繼續撿子集；不可控立即停，改自寫 MVP。
驗收：Telegram 1 對 1 文字進出、webhook secret 驗證、persona AI 回覆+轉真人、inline keyboard 卡片（卡片抽象第一個 renderer）。
對應 change：`telegram-channel`。

### 里程碑 3：Messenger 基本版 + 送 App Review（3–4 人日，送審後平行里程碑 4）
文字進出 + 24 小時窗口邏輯到可 demo（dev mode + 測試粉專），錄 demo、送 `pages_messaging` App Review。
驗收：測試粉專收發、PSID contact 建立、persona 回覆、超窗 tag 行為正確；審核已送出。
對應 change：`messenger-channel`。

### 里程碑 4：LINE OA 1 對 1 + Flex renderer（7–9.5 人日，含 Flex）
webhook 驗簽/去重、reply/push fallback、profile、postback、Flex 範本送出（Simulator JSON 匯入+變數代入）、AI send_card 接 LINE。
驗收：真實 OA 文字+Flex 卡片進出、AI 在 reply token 窗內回覆（量測超時率）、真人走 push 且用量有記錄、postback 進 inbox、persona 送卡片成功。
對應 change：`line-oa-channel`。

### 里程碑 5：Messenger 收尾 + 整合 QA（2.5–5 人日，審核通過後正式上線）
generic template renderer、附件、composer 驗證、四渠道回歸、部署文件。
驗收：正式粉專收發、卡片在 LINE/Messenger/Telegram 三邊呈現正確、persona 送一次卡片三渠道通、每月同步 upstream 流程建立。

### 里程碑 6：完整版（依回饋排序）
LINE 媒體/貼圖、IG DM、知識庫範圍、模型覆寫、WhatsApp interactive renderer、範本管理 UI、報表。

## 架構要點（評估依據摘要）

- 渠道 plugin 化：`internal/inbox/channel/<name>/` 實作 `inbox.Inbox` interface；webhook 型渠道 `Receive` 為 no-op，進訊息走 HTTP handler + ingester queue（per-sender lock）。
- DB 幾乎不用改：`channels` enum 加值一行、inbox config 走加密 JSONB、contact 身分用現成 `contact_channel_identities`、message 用現成 `conversation_messages`（`source_id` 去重、`meta` JSONB 存渠道資料）。
- AI 觸發與渠道無關：conversation assign 給 assistant user 後 inbound hook 觸發 `HandleConversationEvent`；新渠道只要訊息進得了 conversation、回覆出得了 channel，AI 自動能用。
- 最容易漏的觸點：`internal/conversation/message.go` 的 `QueueReply` / `RenderMessageInTemplate` channel switch，漏加回覆直接失敗。
- 卡片訊息：通用 card model 存 message `meta`，`content` 存文字 fallback（inbox 顯示/搜尋/AI 歷史）；比照 WhatsApp template 的 SendMeta 先例。
- 新渠道基準規模（扣 WhatsApp template 特有部分）：後端 1,500–2,500 行 + 測試 800–1,500 行 + 前端 400–700 行。

## 風險

1. **Meta App Review**（關鍵路徑）：退件往返數天至數週。緩解：里程碑 0 備隱私政策/粉專、里程碑 3 一可 demo 就送審、等待期平行做 LINE；自用保底 dev mode + App 角色帳號。
2. **Messenger 24 小時窗口**：超窗只能用合規 message tag，誤用會被停權；tag 選擇保守、UI 標示窗口狀態。
3. **Telegram #651 rebase**：半天止損，風險封頂 +2 人日。
4. **LINE push 成本**：已接受付費；先輕用量實測 reply/push 比例與 AI 超時率再選方案。
5. **卡片抽象過度設計**：只抽象交集、原生 JSON 並存，model 里程碑 1 凍結、之後只加不改。
6. **Fork 分叉面**：渠道變 4 個，共用檔觸點增加。獨立 package、共用檔最小改動、每月同步 upstream；Telegram 若回饋 upstream 合併，分叉少一塊。LINE 預設長期自維護（upstream 無 LINE 討論）。
7. **部署**：四邊 webhook 都要公開 HTTPS；LINE OA 一個帳號只能綁一個 webhook URL，導入時確認不與既有系統衝突。Webhook 驗證不可省（LINE 簽章、Telegram secret token、Meta app secret）。

## 帳號準備清單（使用者，里程碑 0）

- FB：粉專、Business Manager、FB App（開發者帳號）、隱私政策公開 URL、測試粉專。
- LINE：Official Account + Messaging API channel（channel secret / access token），先輕用量免費方案。
- Telegram：BotFather 建 bot 拿 token。
- 共通：公開 HTTPS domain（webhook 入口）、OpenAI-compatible LLM API key、各渠道測試帳號。

## 流程約定

- 規格用 OpenSpec 格式（`openspec/changes/<name>/`：proposal / design / tasks / delta specs），propose → 確認 → apply → archive。本機未安裝 OpenSpec/EGM skill，採其方法論手動執行。
- 設計確認用 EGM 方式：Goldfish 以全新 context 只讀 spec 與相關原始碼挑盲點，findings 修進 spec 後定案。首輪紀錄見 `docs/egm-review-2026-12-15.md`。
- 每月同步 upstream；渠道程式碼獨立 package、共用檔案改動最小化。

## EGM Goldfish review 後修訂（2026-12-15）

兩位全新 context 的 Goldfish（架構角度、平台/成本/時程角度）review 後，下列決策修進計畫與各 change spec，完整 findings 見 `docs/egm-review-2026-12-15.md`：

1. **Fork migration 獨立 runner**：不碰 upstream `migList` semver 機制（版本相撞會靜默跳過 upstream migration）；fork 用獨立 `888crm_migrations` 表 + idempotent DDL，fresh install 另雙寫 `schema.sql`。
2. **卡片 payload 用 opaque action ID** 參照 server 端記錄（Telegram callback_data 僅 64 bytes）；降級不得靜默丟棄主要按鈕，postback 視為不可信輸入。Model 凍結前先以三平台 golden payload fixture 驗證 renderer 純函式。
3. **每渠道明定 prepare 層**（收件人解析、window/token 判定在 send-time 原子 claim），channel Send 需要的新 store interface 一併定義。
4. **LINE AI 成本模型修正**：現有 AI timeout 90 秒 > reply token 1 分鐘窗，且 AI 一 turn 多則訊息（answer+confirm+card+CSAT）只有第一則能用 token。LINE 需 deadline-aware run（約 40 秒預算）、outbound coalescing（同 turn 多列合併為一次 reply/push、≤5 objects）、reply token 存 server-side 不進 message meta。成本以「每 AI turn push 則數」估算。
5. **Persona 語意補齊**：automation 優先序、reopen/handoff 後再指派、assistant 停用處置，寫入 spec scenario；join table 加 `UNIQUE(inbox_id)`（一 inbox 一 assistant）。
6. **Identity scope**：`contact_channel_identities` 為全域唯一（無 inbox 維度）；MVP 明定每渠道單一 inbox（建立第二個同渠道 inbox 時驗證擋下或明確警告），多 inbox 同渠道列完整版並需改 unique key。
7. **Config 欄位命名與 secret allowlist**：encrypt/decrypt、ClearPasswords、update secret-merge 三處都要加新渠道欄位並測試（編輯不填 token 不得清空、GET 不回傳明文）。
8. **新渠道 touchpoint checklist** 寫入 `openspec/project.md`，每渠道 tasks 逐項勾稽。
9. **Per-channel AI 行為表**：CSAT 在新渠道預設關閉（避免無意義訊息燒 LINE 額度）；confirm/suggestions/citations/typing 逐渠道定義降級。
10. **send_card 安全邊界**：記錄 intent、run 結束與文字依序送出；預設只允許範本卡（或 URL allowlist）；per-assistant 開關；turn 計數規則明定。範本子系統單獨估 2–3 人日（schema/API/picker/驗證/snapshot/樹狀變數代入）。
11. **Telegram spike 重新定義**：fetch PR #651、盤點子集檔案與共用檔觸點、試編譯子集，量化 go/no-go 門檻；這是人工移植不是 rebase。
12. **Webhook 生命週期**：註冊/反註冊/token 更換/停用清理/同 token 衝突偵測，列入每渠道 tasks。
13. **Ingest 架構**：明定共用 ingester 抽象或每渠道複製、ack/retry 策略、`source_id` 命名空間前綴（channel:inbox:id）。
14. **事件處置表**：echo、/start、follow/unfollow、postback、reactions 逐渠道定義入列/忽略/activity。
15. **Messenger 審核修正**：自有粉專 standard access 不需 App Review 即可上線（里程碑 5 不以審核通過為閘門）；HUMAN_AGENT tag 是另行審核的 feature，里程碑 0 就申請；profile 存取需 advanced access，nameless contact 取捨先定。超窗政策後端依 sender type 強制：只有真人回覆可帶 HUMAN_AGENT，AI/automation/CSAT 超窗一律擋下。
16. **LINE 配額營運**：quota reconciliation API、80%/95% 警示、額度耗盡 UX；輕用量量測有 censoring，決策以絕對 push 則數/月為準（中→高僅差 NT$400）。
17. **Ops/合規**：staging 測試 OA/粉專、監控警示、單實例假設、Graph API 版本升級、domain 變更 runbook；隱私政策涵蓋 PSID/userId、LLM subprocessor 揭露、資料刪除流程、reply token 不進 API 回應。
18. **工時重估**：Goldfish 依 WhatsApp 實測規模判斷 MVP 現實區間約 **32–46 人日**（原估 24–36 偏樂觀，里程碑與任務加總亦不一致）。計畫以 32–46 為預算區間，里程碑排程時逐項勾稽；完整版為累計值。

## 實作狀態（2026-12-15，里程碑 6 整合收尾）

實際執行里程碑編號與上方計畫略有出入（persona 與卡片拆開、整合收尾為里程碑 6），以 commit 為準。測試依 2026-12-15 決定略過（不以測試為門檻），但每里程碑 `go build ./...`、`go vet ./...`、前端 `pnpm build:main` 通過；**所有渠道尚未 live 驗證**（帳號/憑證未提供），不要把「已實作」講成「已上線可用」。

| 里程碑 | 內容 | Commit | 狀態 |
|---|---|---|---|
| 0 | 計畫、OpenSpec 5 changes、EGM review | `b3c65e12` | 完成；帳號準備未做（見下） |
| 1 | Persona inbox 綁定（`ai_assistant_inboxes`、auto-assign 共用路徑） | `c5857aae` | 程式完成；live 驗證待部署/DB |
| 2 | 通用卡片 model（範本、opaque action ID、AI `send_card`、composer picker） | `ddefef8c` | 完成（renderer 隨各渠道里程碑註冊） |
| 3 | Telegram channel + inline keyboard renderer | `3087d53e` | 程式完成；live 驗證待 bot token |
| 4 | FB Messenger channel + generic template renderer | `7a83aa84` | 程式完成；live 驗證待粉專/App/token |
| 5 | LINE OA channel + Flex renderer（reply token claim、push 用量記錄、AI 40 秒 deadline） | `4aa614cb` | 程式完成；live 驗證待 OA channel secret/access token |
| 6 | 整合收尾：四渠道 touchpoint checklist 核對、文件、Dependabot 盤點 | 本 commit | 完成（見下） |

OpenSpec：`npx @fission-ai/openspec validate --all` 5/5 通過。5 個 change 均未 archive（各有未勾的 tests/live 驗證 task，與實際一致，不假勾）：persona 剩 live 驗證 1 項、telegram 剩 live 驗證 1 項、messenger 剩 tests/live 1 項、line 剩 tests 1 項 + live 驗證 1 項；card-message-model tasks 全勾（三渠道 renderer 均已註冊：telegram inline keyboard、messenger generic、line flex）。

里程碑 6 checklist 核對結果：schema enum（email/livechat/whatsapp/telegram/messenger/line）與 `888crm_migrations` 0001–0005 連續、`schema.sql` 雙寫齊全；secret encrypt/decrypt allowlist、update secret-merge、`ClearPasswords` 三處欄位一致（access_token/app_secret/webhook_verify_token/bot_token/secret_token/page_access_token/channel_secret/channel_access_token）；init initializer、handlers webhook routes、inboxes 驗證/單一 inbox guard/webhook URL computed field、`message.go` QueueReply 與 RenderMessageInTemplate 每渠道 case、CSAT 三渠道預設關（表單 `csat_enabled: false`，啟用時 link message）、aiagent 行為（typing/loading、LINE deadline 與 answer+confirm 合併、send_card）、prepare 層、webhook 生命週期（save/toggle/delete）、source_id 命名空間（`channel:inbox:sender:id`）、事件處置表（各 webhook handler 檔頭）、前端 form/icon/composer/i18n（en-US 81 個新渠道 key 全齊）均核對通過；persona 綁定走 inbox_id 共用路徑，對新渠道 inbox 同樣適用。

里程碑 6 修正三處漏項：① root URL 變更時只重註冊 WhatsApp webhook → 改為 `reconcileWebhookRootURL` 一併重註冊 telegram/messenger/line（否則換 domain 後入訊息靜默斷線到手動重存 inbox）；② `trimInboxFields` 缺 telegram（bot_token/secret_token 未 trim）；③ 前端 InboxList 渠道標籤與 InboxView 說明欄缺 telegram/messenger/line。

### 待帳號 live 驗證清單（彙整）

帳號/憑證到位後逐項驗，未驗前不得宣稱渠道可用：

- **共通**：公開 HTTPS domain + root URL 設定、LLM API key、部署主機（2026-12-15 決定先不部署）；persona 兩 inbox 不同 persona 自動指派/語氣/轉真人。
- **Telegram**（待 BotFather bot token）：文字/附件收發、webhook secret 驗證、persona 回覆+轉真人、inline keyboard 卡片 callback。
- **Messenger**（待粉專/Business Manager/App/page token/隱私政策 URL；自有粉專 standard access 不需 App Review 即可上線，HUMAN_AGENT tag 另行審核）：清單見 `docs/messenger-app-review.md`「待帳號 live 驗證清單」。
- **LINE**（待 OA + Messaging API channel secret/access token，先輕用量）：清單見 `docs/line-oa-setup.md`「Live verification checklist」；含 AI reply token 窗內回覆率、真人 push 用量、Flex/postback。

### 已知限制

- 每渠道單一 inbox（MVP；identity 表無 inbox 維度，第二個同渠道 inbox 建立時擋下）。
- LINE 群組/room 不支援（決策）；Telegram 群組/channel、Messenger IG DM 不支援。
- 前端「新建對話」只有 email/WhatsApp tab；telegram/messenger/line 後端可建對話（聯絡人須已有該渠道 identity），但 UI 未開放主動發起。
- WhatsApp interactive 卡片 renderer 未做（完整版）；卡片在 email/livechat 降級為 fallback 文字。
- 單實例部署假設（in-process locks/queues）。
- i18n 新渠道文案只有 en-US，其他語系 fallback。
- 測試略過（決策）：無 unit/e2e 覆蓋新渠道，靠 build + live 驗證把關。

### Dependabot 警示（2026-12-15 實查，open 5 個）

全部為 upstream 既有依賴（fork 里程碑 commit 未動 go.mod/package.json/pnpm-lock.yaml），本輪未修、未大升級，交每日巡查/另案處理：

| # | 嚴重度 | 套件 | 範圍 | 修復版 | 備註 |
|---|---|---|---|---|---|
| 1、2 | high | npm `zod` | < 4.6.6 | 4.6.6 | 現行 `^3.24.1`，修復需大版 3→4 另案評估（package.json 與 pnpm-lock.yaml 各一警示） |
| 3 | medium | npm `postcss-selector-parser` | < 6.1.5 | 6.1.5 | transitive（pnpm-lock.yaml） |
| 4 | medium | npm `glob` | <= 14.0.5 | 14.0.6 | transitive（pnpm-lock.yaml） |
| 5 | low | go `github.com/disintegration/imaging` | <= 1.6.2 | 無 | 無修復版，crafted TIFF crash |
