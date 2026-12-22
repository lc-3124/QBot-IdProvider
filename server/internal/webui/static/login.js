(function () {
  var card = document.querySelector(".card");
  var next = card ? card.getAttribute("data-next") || "/" : "/";
  var startBtn = document.getElementById("start");
  var refreshBtn = document.getElementById("refresh");
  var panel = document.getElementById("panel");
  var codeEl = document.getElementById("code");
  var cmdEl = document.getElementById("command");
  var statusEl = document.getElementById("status");
  var dot = document.getElementById("dot");
  var countdownEl = document.getElementById("countdown");
  var timer = null;
  var poller = null;
  var expireAt = 0;

  function fmt(sec) {
    if (sec < 0) sec = 0;
    var m = Math.floor(sec / 60), s = sec % 60;
    return m + ":" + (s < 10 ? "0" : "") + s;
  }

  function tick() {
    var left = Math.round((expireAt - Date.now()) / 1000);
    countdownEl.textContent = fmt(left);
    if (left <= 0) {
      clearInterval(timer);
      stopPolling();
      setStatus("err", "登录码已过期，请换一个");
    }
  }

  function setStatus(kind, text) {
    statusEl.textContent = text;
    dot.className = "dot " + kind;
  }

  function stopPolling() {
    if (poller) { clearInterval(poller); poller = null; }
  }

  function start(force) {
    startBtn.disabled = true;
    stopPolling();
    fetch("/api/login/code", { method: "POST", credentials: "same-origin", headers: { "Accept": "application/json" } })
      .then(function (r) {
        return r.json().then(function (j) { return { ok: r.ok, body: j }; });
      })
      .then(function (res) {
        if (!res.ok) throw new Error(res.body.error_description || res.body.error || "生成登录码失败");
        panel.hidden = false;
        codeEl.textContent = res.body.code;
        cmdEl.textContent = res.body.command || ("登录 " + res.body.code);
        expireAt = Date.now() + (res.body.expires_in || 300) * 1000;
        clearInterval(timer);
        timer = setInterval(tick, 1000);
        tick();
        setStatus("live", "等待群内确认…");
        poll();
        poller = setInterval(poll, 2000);
      })
      .catch(function (e) {
        setStatus("err", e.message || "出错了");
        startBtn.disabled = false;
      });
  }

  function poll() {
    fetch("/api/login/status", { credentials: "same-origin", headers: { "Accept": "application/json" } })
      .then(function (r) { return r.json(); })
      .then(function (j) {
        if (j.status === "ok") {
          stopPolling();
          clearInterval(timer);
          setStatus("ok", "登录成功，正在跳转…");
          window.location.replace(j.redirect || next || "/");
          return;
        }
        if (j.status === "expired") { stopPolling(); clearInterval(timer); setStatus("err", "登录码已过期，请换一个"); return; }
        if (j.status === "denied") { stopPolling(); clearInterval(timer); setStatus("err", j.message || "登录被拒绝"); }
      })
      .catch(function () { /* 网络抖动，继续轮询 */ });
  }

  if (startBtn) startBtn.addEventListener("click", function () { start(true); });
  if (refreshBtn) refreshBtn.addEventListener("click", function () { start(true); });
})();
