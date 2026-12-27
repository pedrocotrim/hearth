(function () {
  if (window.__hearthBound) return;
  window.__hearthBound = true;

  var progressTimer = null;
  var savedTimers = new WeakMap();

  document.addEventListener("htmx:configRequest", function (event) {
    var node = document.getElementById("csrf");
    if (node && node.dataset.token) {
      event.detail.headers["X-CSRF-Token"] = node.dataset.token;
    }
  });

  function showProgress() {
    var bar = document.getElementById("htmx-progress");
    if (!bar) return;
    if (progressTimer) window.clearTimeout(progressTimer);
    progressTimer = window.setTimeout(function () {
      bar.classList.add("is-active");
    }, 120);
  }

  function hideProgress() {
    if (progressTimer) {
      window.clearTimeout(progressTimer);
      progressTimer = null;
    }
    var bar = document.getElementById("htmx-progress");
    if (bar) bar.classList.remove("is-active");
  }

  document.addEventListener("htmx:beforeRequest", showProgress);
  document.addEventListener("htmx:afterRequest", function (event) {
    hideProgress();
    var target = event.detail.target;
    if (!target || !target.classList.contains("utility-feedback")) return;
    if (!event.detail.successful) return;
    target.classList.add("is-saved");
    target.textContent = "Saved";
    var prev = savedTimers.get(target);
    if (prev) window.clearTimeout(prev);
    savedTimers.set(target, window.setTimeout(function () {
      if (target.classList.contains("is-saved")) {
        target.textContent = "";
        target.classList.remove("is-saved");
      }
    }, 1600));
  });

  function showRequestError(event) {
    hideProgress();
    var target = event.detail.target;
    var xhr = event.detail.xhr;
    var message = "";
    if (event.type === "htmx:sendError") {
      message = "Could not reach Hearth. Check your connection and try again.";
    } else {
      var contentType = (xhr && xhr.getResponseHeader && xhr.getResponseHeader("Content-Type")) || "";
      var response = xhr && xhr.responseText ? xhr.responseText.trim() : "";
      if (response && contentType.toLowerCase().indexOf("text/plain") === 0) {
        message = response;
      } else if (xhr && xhr.status === 403) {
        message = "The form expired or you don't have permission. Refresh the page and try again.";
      } else if (xhr && xhr.status) {
        message = "Something went wrong (HTTP " + xhr.status + "). Refresh the page and try again.";
      }
    }
    if (target && target.classList.contains("utility-feedback")) {
      target.classList.remove("is-saved");
      target.textContent = message || "Could not save this utility setting. Try again.";
      return;
    }
    var main = document.getElementById("main");
    if (!main) return;
    var alert = main.querySelector("[data-htmx-error]");
    if (!alert) {
      alert = document.createElement("p");
      alert.className = "alert";
      alert.setAttribute("role", "alert");
      alert.setAttribute("data-htmx-error", "");
      main.prepend(alert);
    }
    alert.textContent = message || "Something went wrong. Refresh the page and try again.";
    if (typeof alert.scrollIntoView === "function") {
      alert.scrollIntoView({ block: "nearest" });
    }
  }

  document.addEventListener("htmx:responseError", showRequestError);
  document.addEventListener("htmx:sendError", showRequestError);

  document.addEventListener("htmx:confirm", function (event) {
    var question = event.detail && event.detail.question;
    if (!question) return;
    var dialog = document.getElementById("confirm-dialog");
    if (!dialog || typeof dialog.showModal !== "function") return;
    event.preventDefault();
    var msg = dialog.querySelector("[data-confirm-message]");
    if (msg) msg.textContent = question;
    var handled = false;
    function onClose() {
      dialog.removeEventListener("close", onClose);
      if (handled) return;
      handled = true;
      if (dialog.returnValue === "confirm") {
        event.detail.issueRequest(true);
      }
    }
    dialog.returnValue = "cancel";
    dialog.addEventListener("close", onClose);
    dialog.showModal();
  });

  function formatCents(cents, symbol) {
    var sign = "";
    if (cents < 0) {
      sign = "-";
      cents = -cents;
    }
    var frac = String(cents % 100);
    if (frac.length < 2) frac = "0" + frac;
    var whole = String(Math.floor(cents / 100)).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
    return sign + symbol + whole + "." + frac;
  }

  function cssVar(name, fallback) {
    var v = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
    return v || fallback;
  }

  function hexToRGBA(hex, alpha) {
    var clean = hex.replace("#", "").trim();
    if (clean.length === 3) {
      clean = clean[0] + clean[0] + clean[1] + clean[1] + clean[2] + clean[2];
    }
    if (clean.length !== 6) return "rgba(194, 84, 35, " + alpha + ")";
    var r = parseInt(clean.slice(0, 2), 16);
    var g = parseInt(clean.slice(2, 4), 16);
    var b = parseInt(clean.slice(4, 6), 16);
    return "rgba(" + r + ", " + g + ", " + b + ", " + alpha + ")";
  }

  function renderSpendingChart() {
    if (window.__hearthChart) {
      window.__hearthChart.destroy();
      window.__hearthChart = null;
    }
    var canvas = document.querySelector(".spending-chart");
    if (!canvas || !canvas.dataset.chart || typeof Chart === "undefined") return;
    var payload;
    try {
      payload = JSON.parse(canvas.dataset.chart);
    } catch (err) {
      return;
    }
    var householdColor = cssVar("--chart-household", "#c25423");
    var gridColor = cssVar("--chart-grid", "#e5e2da");
    var tickColor = cssVar("--chart-tick", "#767168");
    var borderColor = cssVar("--chart-border", "#d3cec3");
    var tooltipBg = cssVar("--chart-tooltip-bg", "#181715");
    var tooltipTitle = cssVar("--chart-tooltip-title", "#b8b2a8");
    var tooltipBody = cssVar("--chart-tooltip-body", "#f4f2ee");
    var pointBorder = cssVar("--chart-point-border", "#ffffff");
    var inkColor = cssVar("--ink", "#181715");

    var darkPalette = ["#e2e8f0", "#60a5fa", "#34d399", "#fbbf24", "#c084fc", "#f472b6", "#38bdf8"];
    var lightPalette = ["#181715", "#2563eb", "#157347", "#9a451c", "#7c3aed", "#be123c", "#0f766e"];
    var isDark = document.documentElement.dataset.theme === "dark" ||
      (!document.documentElement.dataset.theme && window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches);
    var personPalette = isDark ? darkPalette : lightPalette;

    var ctx = canvas.getContext("2d");
    var personIdx = 0;

    var datasets = (payload.datasets || []).map(function (series) {
      var isHousehold = series.label === "Household";
      var color = isHousehold ? householdColor : personPalette[personIdx++ % personPalette.length];
      var bg = "transparent";
      if (isHousehold && ctx) {
        var grad = ctx.createLinearGradient(0, 0, 0, 260);
        grad.addColorStop(0, hexToRGBA(color, isDark ? 0.24 : 0.16));
        grad.addColorStop(1, hexToRGBA(color, 0));
        bg = grad;
      }
      return {
        label: series.label,
        data: series.cents.map(function (cents) { return cents / 100; }),
        cents: series.cents,
        borderColor: color,
        backgroundColor: bg,
        pointBackgroundColor: color,
        pointBorderColor: pointBorder,
        pointBorderWidth: 1.5,
        pointRadius: 0,
        pointHoverRadius: 5,
        borderWidth: isHousehold ? 2.25 : 1.75,
        fill: isHousehold,
        tension: 0.25,
        order: series.order
      };
    });

    window.__hearthChart = new Chart(canvas, {
      type: "line",
      data: { labels: payload.labels, datasets: datasets },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        interaction: { mode: "index", intersect: false },
        plugins: {
          legend: {
            position: "bottom",
            labels: {
              color: inkColor,
              boxWidth: 10,
              boxHeight: 10,
              usePointStyle: true,
              pointStyle: "circle",
              padding: 16,
              font: { size: 12, family: "Inter, system-ui, sans-serif" }
            }
          },
          tooltip: {
            backgroundColor: tooltipBg,
            titleColor: tooltipTitle,
            bodyColor: tooltipBody,
            cornerRadius: 8,
            padding: 10,
            boxPadding: 5,
            callbacks: {
              label: function (item) {
                var cents = item.dataset.cents[item.dataIndex];
                return " " + item.dataset.label + "  " + formatCents(cents, payload.symbol);
              }
            }
          }
        },
        scales: {
          x: {
            grid: { display: false },
            ticks: { color: tickColor, maxRotation: 0, autoSkip: true, font: { size: 11 } },
            border: { color: borderColor }
          },
          y: {
            beginAtZero: true,
            grid: { color: gridColor },
            border: { display: false },
            ticks: {
              color: tickColor,
              font: { size: 11 },
              callback: function (value) {
                return formatCents(Math.round(value * 100), payload.symbol);
              }
            }
          }
        }
      }
    });
  }

  function syncThemeButtons() {
    var current = "system";
    try {
      var saved = localStorage.getItem("hearth-theme");
      if (saved === "light" || saved === "dark") current = saved;
    } catch (e) {}
    document.querySelectorAll("[data-theme-choice]").forEach(function (btn) {
      btn.setAttribute("aria-pressed", btn.getAttribute("data-theme-choice") === current ? "true" : "false");
    });
  }

  function dismissToast(wrap) {
    if (!wrap) return;
    var notice = wrap.querySelector(".notice");
    if (!notice) {
      wrap.remove();
      return;
    }
    notice.classList.add("is-leaving");
    window.setTimeout(function () {
      wrap.remove();
    }, 220);
  }

  function initToast() {
    var wrap = document.querySelector("[data-toast-wrap]");
    if (!wrap) return;
    try {
      var url = new URL(window.location.href);
      if (url.searchParams.has("notice")) {
        url.searchParams.delete("notice");
        window.history.replaceState({}, "", url.pathname + (url.search ? url.search : "") + url.hash);
      }
    } catch (e) {}
    if (wrap.dataset.toastInit) return;
    wrap.dataset.toastInit = "1";
    var timer = null;
    function schedule() {
      if (timer) window.clearTimeout(timer);
      timer = window.setTimeout(function () { dismissToast(wrap); }, 4500);
    }
    wrap.addEventListener("mouseenter", function () {
      if (timer) window.clearTimeout(timer);
    });
    wrap.addEventListener("mouseleave", schedule);
    schedule();
  }

  function onPageReady() {
    renderSpendingChart();
    syncThemeButtons();
    initToast();
  }

  document.addEventListener("DOMContentLoaded", onPageReady);
  document.addEventListener("htmx:afterSwap", onPageReady);

  if (window.matchMedia) {
    var mq = window.matchMedia("(prefers-color-scheme: dark)");
    if (mq.addEventListener) {
      mq.addEventListener("change", renderSpendingChart);
    }
  }

  document.addEventListener("change", function (event) {
    var sel = event.target.closest("select[data-autosubmit]");
    if (sel && sel.form) {
      if (typeof sel.form.requestSubmit === "function") {
        sel.form.requestSubmit();
      } else {
        sel.form.submit();
      }
    }
  });

  document.addEventListener("input", function (event) {
    var input = event.target.closest("[data-bill-search]");
    if (!input) return;
    var q = input.value.trim().toLowerCase();
    document.querySelectorAll("[data-month-group]").forEach(function (group) {
      var visible = 0;
      group.querySelectorAll("tr[data-bill-search-text]").forEach(function (row) {
        var text = (row.getAttribute("data-bill-search-text") || "").toLowerCase();
        var show = q === "" || text.indexOf(q) !== -1;
        row.hidden = !show;
        if (show) visible++;
      });
      group.hidden = visible === 0;
    });
  });

  document.addEventListener("click", function (event) {
    var dismiss = event.target.closest("[data-dismiss-toast]");
    if (dismiss) {
      dismissToast(dismiss.closest("[data-toast-wrap]"));
      return;
    }

    var themeBtn = event.target.closest("[data-theme-choice]");
    if (themeBtn) {
      var choice = themeBtn.getAttribute("data-theme-choice");
      try {
        if (choice === "light" || choice === "dark") {
          localStorage.setItem("hearth-theme", choice);
          document.documentElement.dataset.theme = choice;
        } else {
          localStorage.removeItem("hearth-theme");
          delete document.documentElement.dataset.theme;
        }
      } catch (e) {}
      syncThemeButtons();
      renderSpendingChart();
      return;
    }

    var button = event.target.closest("[data-copy]");
    if (button) {
      var source = document.getElementById(button.getAttribute("data-copy"));
      if (!source || !navigator.clipboard) return;
      var text = source.value || source.textContent || "";
      navigator.clipboard.writeText(text).then(function () {
        var previous = button.textContent;
        button.textContent = "Copied";
        window.setTimeout(function () {
          button.textContent = previous;
        }, 1400);
      });
      return;
    }

    var row = event.target.closest("tr[data-row-href]");
    if (row && !event.target.closest("a, button, input, select, textarea, label, form")) {
      var link = row.querySelector("a[href]");
      if (link) link.click();
    }
  });
})();
