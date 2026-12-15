# Messenger App Review / 上線文件（888crm 里程碑 4）

狀態：code-complete，待使用者提供 FB App / 粉專 / token 後做 live 驗證與送審。
本文件是送審 package 的文件部分；demo 錄影與實際送審待帳號到位。

## 重要修正：自有粉專不需 App Review 即可上線

依 EGM review（`docs/egm-review-2026-12-15.md`）修訂：

- **自有粉專 + standard access**：App 管理員/開發者自己的粉專，用
  `pages_messaging` 等權限的 standard access 即可對一般使用者收發訊息，
  **不需要等 App Review 通過才能上線**。里程碑不以審核為閘門。
- **HUMAN_AGENT tag 是另行審核的 feature**：24 小時窗口外用
  `MESSAGE_TAG` + `HUMAN_AGENT`（真人回覆、最後 inbound 後 7 天內）需要
  在 App Dashboard 另外申請 Human Agent 權限。未核准前，inbox 設定
  `human_agent_tag_enabled` 保持關閉（預設），超窗回覆會被後端明確擋下，
  不會靜默丟棄、也不會誤用 tag。核准後才在 inbox 表單打開開關。
- **Profile 存取需 advanced access**：讀取顧客姓名/頭像
  （`GET /{psid}?fields=first_name,last_name,profile_pic`）對非 App 角色
  使用者需要 `pages_messaging` 的 advanced access（即 App Review）。
  未核准前 profile 取得會失敗，程式降級為 nameless contact
  （「Contact」），不擋收訊；核准後新訊息會自動補上姓名/頭像。

## 需要的權限

| 權限 / feature | 用途 | 存取層級 |
|---|---|---|
| `pages_messaging` | 收發粉專 Messenger 訊息、generic template、附件 | standard（自有粉專）/ advanced（profile、對外規模化） |
| `pages_manage_metadata` | 訂閱粉專 webhook（`subscribed_apps`） | standard |
| `pages_read_engagement`（或 `pages_show_list`） | 讀粉專基本資料驗證 token | standard |
| Human Agent（feature） | 超窗真人回覆 `HUMAN_AGENT` tag | 另行申請審核 |

## 設定步驟（帳號到位後）

1. Meta for Developers 建立 App（類型 Business），加入 Messenger 產品。
2. 粉專綁 Business Manager；App 加入粉專管理員。
3. Messenger 設定頁產生 **Page access token**（長效），記下 Page ID、
   App ID、App secret。
4. 888crm 新增 Messenger inbox，填 Page ID / Page access token /
   App ID / App secret；webhook verify token 用表單自動產生的值。
   - App root URL 為公開 HTTPS 且 App ID/secret 已填時，存檔會自動：
     註冊 App 層 Page-object webhook callback
     （`POST /{app-id}/subscriptions`，Meta 會打 GET `hub.challenge` 驗證）
     並訂閱粉專欄位（`POST /{page-id}/subscribed_apps`：
     messages、messaging_postbacks、messaging_optins、
     message_deliveries、message_reads、messaging_referrals）。
   - 自動註冊失敗時手動：Meta App > Messenger > Settings > Webhooks，
     Callback URL 填 inbox 表單顯示的
     `https://<domain>/webhooks/messenger/{inbox_id}`，
     Verify Token 填表單值，訂閱上述欄位，並把粉專加入訂閱。
5. 用個人帳號私訊粉專驗證：inbox 出現對話（PSID contact）、回覆送達、
   卡片（generic template）按鈕 postback 回到對話、附件收發。
6. 停用/刪除 inbox 時程式會自動取消粉專訂閱
   （`DELETE /{page-id}/subscribed_apps`）；App 層 callback 不自動移除
   （可能與其他用途共用），如需清理到 Meta Dashboard 手動刪除。

## App Review 送審 package（advanced access / Human Agent）

送審時機：自有粉專先上線；要 profile 姓名/頭像（advanced access）或
HUMAN_AGENT 時再送，不擋上線。

- **隱私政策 URL**（公開 HTTPS）：需涵蓋
  - 收集 PSID、訊息內容、附件，用途為客服回覆；
  - 訊息可能送交 LLM 服務商（AI persona）處理，揭露 subprocessor；
  - 資料保存期間與刪除方式（使用者可要求刪除，含 PSID 對應 contact）；
  - 不出售資料、不做廣告受眾。
- **資料刪除流程**：提供聯絡信箱或刪除說明頁；收到要求後刪除 contact
  與其對話/訊息（888crm contact 刪除功能），並回覆確認。
- **Demo 錄影步驟**（送 `pages_messaging` advanced access 時）：
  1. 測試使用者私訊粉專 → 888crm inbox 出現對話與姓名/頭像；
  2. 客服在 888crm 回覆文字 → Messenger 收到；
  3. 客服送卡片（generic template）→ 點按鈕 → postback 回到對話；
  4. AI persona 自動回覆一則；
  5. 展示 24 小時窗口提示（超窗 composer 警示）。
- **Human Agent 申請說明**：真人客服需要在 24 小時後（7 天內）回覆
  顧客的售後問題；AI/自動化訊息永遠不使用此 tag（後端強制：
  只有真人打字回覆可帶 tag，AI/automation/CSAT 超窗一律擋下），
  不做行銷內容。
- **測試帳號**：提供 Meta 審核用的測試粉專與可登入 888crm 的測試
  客服帳號（或錄影完整流程）。

## 24 小時窗口政策（程式強制，非僅 UI）

- 窗口內（最後 inbound < 24h）：`messaging_type=RESPONSE`。
- 窗口外：只有真人回覆 + inbox 已啟用 `human_agent_tag_enabled`
  （代表 feature 已核准）+ 最後 inbound < 7 天，才用
  `MESSAGE_TAG`/`HUMAN_AGENT`。
- 其他情況（AI/automation/CSAT 超窗、tag 未啟用、超過 7 天）：
  QueueReply 階段明確失敗並記錄 log，訊息不入列；已入列但送出時
  窗口剛關閉的，channel Send 會再檢查並把訊息標記 failed。
- Composer 顯示窗口狀態（即將關閉/已關閉/是否可用 HUMAN_AGENT）。

## 待帳號 live 驗證清單

- [ ] 真實粉專 webhook GET 驗證 + POST 簽章（X-Hub-Signature-256）
- [ ] 文字/附件（圖/影/音/檔）收發、sticker/location 呈現
- [ ] PSID contact 建立、profile 姓名/頭像（standard vs advanced 差異）
- [ ] generic template 卡片送出 + postback/quick reply 回對話
- [ ] 24h 窗口：窗口內回覆、超窗擋下訊息、（核准後）HUMAN_AGENT 送出
- [ ] AI persona 回覆 + typing indicator、轉真人
- [ ] Page token 失效時 token_invalid 提示
- [ ] 停用/刪除 inbox 後粉專訂閱取消
