import { test } from "node:test";
import assert from "node:assert/strict";
import { noticeSeverity, noticeText } from "./notices.js";

test("a notice is as severe as its words, unless it is told otherwise", () => {
  for(const [text, severity] of [
    ["Сеть недоступна — сообщение не отправлено", "error"], ["Сообщение не принято", "error"], ["Не удалось установить klax v1.2.3", "error"],
    ["Сервис перезапускается...", "warning"], ["klax обновился", "info"], ["Устанавливается klax v1.2.3...", "info"], ["Установлен klax v1.2.3", "info"],
    ["💤 Свободен", "info"], ["🔄 Работает (5s)", "warning"],
  ]) assert.equal(noticeSeverity(text), severity, text);
  assert.equal(noticeSeverity("plain", { error: true }), "error");
});

test("the icon of a messenger gives way to that of the page", () => {
  assert.equal(noticeText("🔄 Сервис перезапускается..."), "Сервис перезапускается...");
});
