# EGM Goldfish Review — 2026-12-15

方法：EGM（Elephant-Goldfish Model）方式。兩位全新 context 的 Goldfish 只讀
`docs/888crm-plan.md`、`openspec/` 規格與相關原始碼，不帶對話背景，分別從
「架構與實作可行性」與「平台限制/成本/合規/時程」角度挑盲點。Findings
彙整如下；已修進計畫/spec 的標「已修」，取捨理由一併記錄。

## 總評

方向可行，但原 spec 是決策摘要等級；多個關鍵機制（fork migration、
postback payload、prepare 層、reply token 生命週期）沒有家，工時系統性
偏低。修訂後 MVP 預算區間改為約 32–46 人日（原估 24–36）。

## Blocker 級 findings（皆已修）

1. **Fork migration 與 upstream 版本相撞**：migration 是 semver 單調比較，
   fork 加版號會讓 upstream migration 被靜默跳過。→ 已修：獨立
   `888crm_migrations` runner + idempotent DDL，schema.sql 雙寫。
2. **卡片 payload 編碼未定就凍結 model**：Telegram callback_data 64 bytes
   vs LINE 300 字元 vs Messenger 1000 字元；carousel 在 Telegram 無對應。
   → 已修：opaque action ID 參照 server 記錄、凍結前 golden fixture 驗證、
   不得靜默丟主要按鈕、postback 為不可信輸入。
3. **收件人解析/渠道狀態 prepare 層不存在於 spec**：Send 拿不到平台 ID，
   LINE token 必須 send-time 原子 claim。→ 已修：每渠道明定 prepare 層與
   store interface。
4. **AI 延遲與多則訊息推翻 LINE 免費假設**：AI timeout 90 秒 > 1 分鐘窗；
   一 turn 多列訊息只有第一列能用 token，其餘付費 push；無 coalescing。
   → 已修：deadline-aware run（約 40 秒）、outbound coalescing、token
   server-side 原子 claim 不進 meta、成本以每 turn push 則數估。
5. **Messenger App Review 假設兩頭錯**：自有粉專 standard access 不需
   review 即可上線；HUMAN_AGENT tag 反而是另行審核的 feature；profile
   存取需 advanced access。→ 已修：里程碑 5 不以審核為閘門、Human Agent
   里程碑 0 申請、nameless contact 取捨先定。

## Major 級 findings（皆已修或排入）

- Persona 觸發語意：automation async 覆寫、reopen/handoff 再指派、assistant
  停用卡死。→ spec 補 scenario 與優先序；join table 加 UNIQUE(inbox_id)。
- Identity 全域唯一無 inbox 維度，多 inbox 同渠道合併聯絡人、跨 persona
  洩漏。→ MVP 明定每渠道單一 inbox，多 inbox 列完整版改 unique key。
- Config 加密/遮罩是欄位名 allowlist，新渠道 secret 可能明文存取。
  → 每渠道明定欄位名與三處 allowlist + 測試。
- Channel touchpoint 清單不完整（init/handlers/inboxes/conversation/CSAT/
  frontend/i18n 等）。→ checklist 寫入 openspec/project.md。
- CSAT/AI 渠道行為無政策：CSAT 會送無意義訊息燒 LINE 額度；suggestions/
  citations/typing/handoff form 降級未定。→ per-channel AI 行為表，CSAT
  新渠道預設關閉。
- send_card 副作用與安全：即時送出 vs run 結束、LLM 任意 URL 釣魚面、
  per-assistant gating、turn 計數。→ 記錄 intent 依序送、預設範本卡、
  估計上調 1–1.5 人日。
- 範本儲存黑盒：schema/CRUD/snapshot/變數代入 injection。→ 單獨估 2–3
  人日，樹狀代入、snapshot 語意明定。
- Telegram salvage 自相矛盾：rebase ≠ 撿子集。→ spike 改子集盤點+試編譯，
  量化 go/no-go。
- Webhook 註冊生命週期缺席（setWebhook/subscribed_apps/token 更換/停用）。
  → 列入每渠道 tasks。
- Ingest 架構未定：ingester 是 WhatsApp 專屬；ack/retry、source_id 命名
  空間未定。→ 明定抽象取捨與 `channel:inbox:id` 前綴。
- 事件分類學缺席：echo、/start、follow/unfollow、reactions。→ 事件處置表。
- LINE 配額營運：shared quota、輕用量量測 censoring、耗盡行為、警示。
  → reconciliation API、80%/95% 警示、絕對則數決策。
- 超窗政策後端依 sender type 強制（AI/automation/CSAT 不得帶 HUMAN_AGENT）。
- Reply token 競態/多 token/redelivery/retry-key 冪等。→ 原子 claim、
  Send 內 fallback、X-Line-Retry-Key。
- 憑證生命週期：Page token 取得方式、權限清單、輪換、失效偵測、secret
  保留更新。→ 列入規格與 runbook。
- Ops 缺席：staging 測試帳號、監控警示、單實例假設、API 版本升級、
  domain 變更。→ 補 ops 章節要求。
- 合規：隱私政策內容、LLM subprocessor 揭露、資料刪除、媒體保留、token
  不進 API。→ 里程碑 0 合規清單。
- 入站非文字訊息 day-one 處置、原生 inbox 並行回覆（Business Suite/OA
  Manager 預設自動回覆）雙回風險。→ 入站矩陣 + 里程碑 0 設定檢查。
- 工時勾稽不一致、WhatsApp 基準低估約一倍、完整版累計/增量未標。
  → MVP 預算改 32–46 人日，完整版標明累計。

## Minor（已記錄，實作期處理）

文字格式/長度轉換與拆分、範本儲存估計、真平台 e2e 不可 CI 化（改
fixture contract test + 手動驗證清單）、卡片圖片託管與 URL allowlist、
altText/平台上限表、SSRF 與 token log 遮罩、i18n 無 zh-TW 取捨、
upstream remote push 停用、go.mod module path 維持 upstream 決策。

## 已驗證站得住的宣稱

Inbox interface 小而乾淨、WhatsApp webhook/ingester 是真先例；enum/
identity/meta schema 存在且改動面小；AI 觸發與渠道無關；SendMeta
envelope 先例；RenderMessageInTemplate 未知渠道 error 的陷阱屬實；
LINE reply/push 模型與 Messenger 24h window 描述正確；卡片抽象策略
（交集+原生繞過+先凍結）方向正確；排除 LINE 群組確實省一大塊複雜度。

## 未採納/延後

- Goldfish 建議下一輪 EGM 針對修訂版再跑：採納，排在里程碑 1 model
  凍結前執行，本輪先把決策寫入。
- 完整版工時未逐項重估：延後到 MVP 驗收後依實測速率重估。
