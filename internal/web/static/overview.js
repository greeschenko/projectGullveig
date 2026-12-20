(function () {
  function init() {
    const $ = (id) => document.getElementById(id);

    function api(path, opts) {
      const o = Object.assign({ credentials: 'same-origin' }, opts || {});
      o.headers = Object.assign({ 'Content-Type': 'application/json' }, opts && opts.headers ? opts.headers : {});
      return fetch('/api' + path, o);
    }

    function field(obj, name) {
      if (!obj) return undefined;
      if (name in obj) return obj[name];
      const lname = name.toLowerCase();
      for (const k of Object.keys(obj)) {
        if (k.toLowerCase() === lname) return obj[k];
      }
      return undefined;
    }

    function fmtSigned(v, digits) {
      const n = Number(v) || 0;
      return (n > 0 ? '+' : '') + n.toFixed(digits);
    }

    function setSigned(el, value, digits, suffix) {
      if (!el) return;
      const n = Number(value) || 0;
      el.textContent = fmtSigned(n, digits) + (suffix || '');
      el.classList.remove('pos', 'neg');
      el.classList.add(n < 0 ? 'neg' : 'pos');
    }

    // ---- Start wizard ----
    const wizard = $('start-wizard');

    function selectPreset(preset) {
      const hidden = $('wizard-strategy');
      if (hidden) hidden.value = preset;
      document.querySelectorAll('#preset-grid .preset').forEach((b) => {
        b.classList.toggle('selected', b.dataset.preset === preset);
      });
      const show = { grid: ['w-grid'], grid_guarded: ['w-grid', 'w-guard'], dca: ['w-dca'], momentum: ['w-mom'] }[preset] || ['w-grid'];
      ['w-grid', 'w-guard', 'w-dca', 'w-mom'].forEach((cls) => {
        document.querySelectorAll('.wizard-grid label.' + cls).forEach((el) => {
          el.style.display = show.includes(cls) ? '' : 'none';
        });
      });
    }

    function openWizard() {
      if (!wizard) return;
      wizard.hidden = false;
      selectPreset($('wizard-strategy') ? $('wizard-strategy').value : 'grid');
      const err = $('wizard-error');
      if (err) err.textContent = '';
      const sym = $('wizard-symbol');
      if (sym) setTimeout(() => sym.focus(), 30);
    }

    function closeWizard() {
      if (wizard) wizard.hidden = true;
    }

    document.querySelectorAll('#preset-grid .preset').forEach((b) => {
      b.addEventListener('click', () => selectPreset(b.dataset.preset));
    });

    function numVal(id, fallback) {
      const el = $(id);
      const v = el ? parseFloat(el.value) : NaN;
      return Number.isFinite(v) ? v : fallback;
    }

    async function submitWizard() {
      const errEl = $('wizard-error');
      if (errEl) errEl.textContent = '';
      const strategy = ($('wizard-strategy') || {}).value || 'grid';
      const symbol = (($('wizard-symbol') || {}).value || '').trim().toUpperCase();
      const budgetQuote = numVal('wizard-budget-quote', 0);
      const budgetBase = numVal('wizard-budget-base', 0);
      if (!/^[A-Z0-9]{4,24}$/.test(symbol)) {
        if (errEl) errEl.textContent = 'Please enter a trading pair like ETHUSDT.';
        return;
      }
      if (!(budgetQuote > 0)) {
        if (errEl) errEl.textContent = 'Budget must be greater than zero.';
        return;
      }
      const params = {};
      if (strategy === 'grid' || strategy === 'grid_guarded') {
        params.priceRange = numVal('w-priceRange', 60);
        params.gridSize = numVal('w-gridSize', 12);
        params.tradeAmount = numVal('w-tradeAmount', 0.01);
        if (strategy === 'grid_guarded') {
          params.lookback = numVal('w-lookback', 20);
          params.maxTrendPct = numVal('w-maxTrendPct', 2);
          params.maxVolPct = numVal('w-maxVolPct', 0.5);
        }
      } else if (strategy === 'dca') {
        params.buyQuote = numVal('w-buyQuote', 100);
        params.dropStepPct = numVal('w-dropStepPct', 1);
        params.takeProfitPct = numVal('w-takeProfitPct', 1.5);
      } else if (strategy === 'momentum') {
        params.fastTicks = numVal('w-fastTicks', 5);
        params.slowTicks = numVal('w-slowTicks', 20);
        params.tradeQuote = numVal('w-tradeQuote', 100);
        params.thresholdPct = numVal('w-thresholdPct', 0);
      }
      const btn = $('wizard-submit');
      if (btn) btn.disabled = true;
      try {
        const res = await api('/bots', {
          method: 'POST',
          body: JSON.stringify({ symbol, strategy, budgetQuote, budgetBase, params, intervalSeconds: 15 }),
        });
        if (!res.ok) {
          let msg = 'Could not start the bot (HTTP ' + res.status + ')';
          try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
          if (errEl) errEl.textContent = msg;
          return;
        }
        closeWizard();
        refreshAll();
      } catch (e) {
        if (errEl) errEl.textContent = e.message || String(e);
      } finally {
        if (btn) btn.disabled = false;
      }
    }
    const submitBtn = $('wizard-submit');
    if (submitBtn) submitBtn.addEventListener('click', submitWizard);
    if (wizard) {
      wizard.addEventListener('click', (e) => {
        if (e.target === wizard) closeWizard();
      });
    }

    // ---- Actions (delegated because overview is refreshed by HTMX) ----
    document.addEventListener('click', async (e) => {
      const t = e.target;
      if (!(t instanceof Element)) return;
      if (t.closest('.js-start-bot')) { openWizard(); return; }
      if (t.closest('.js-close-wizard')) { closeWizard(); return; }
      if (t.closest('.js-open-chat')) {
        const toggle = document.getElementById('chat-toggle');
        if (toggle) toggle.click();
        return;
      }
      const stopBot = t.closest('.js-stop-bot');
      if (stopBot) {
        stopBot.disabled = true;
        try {
          await api('/bots/' + encodeURIComponent(stopBot.dataset.bot), { method: 'DELETE' });
        } finally {
          refreshAll();
        }
        return;
      }
      if (t.closest('.js-stop-all')) {
        if (!window.confirm('Stop all bots and pause trading?')) return;
        try {
          await api('/emergency-stop', { method: 'POST', body: '{}' });
        } finally {
          refreshAll();
        }
        return;
      }
      if (t.closest('.js-resume')) {
        try {
          await api('/resume', { method: 'POST', body: '{}' });
        } finally {
          refreshAll();
        }
      }
    });

    function refreshAll() {
      if (window.htmx) window.htmx.trigger(document.body, 'refresh');
      updateResults();
      loadActivity();
      loadChartData();
    }

    // ---- Results ----
    async function updateResults() {
      try {
        const res = await api('/portfolio');
        if (!res.ok) return;
        const p = await res.json();
        setSigned($('res-total'), field(p, 'totalPnL'), 2, ' USDT');
        setSigned($('res-return'), field(p, 'returnPct'), 2, '%');
        const net = $('res-net'); if (net) net.textContent = Number(field(p, 'totalNetWorth') || 0).toFixed(2);
        const init = $('res-initial'); if (init) init.textContent = Number(field(p, 'initialWorth') || 0).toFixed(2);
        const realized = $('res-realized'); if (realized) realized.textContent = fmtSigned(field(p, 'realized'), 4);
        const unreal = $('res-unrealized'); if (unreal) unreal.textContent = fmtSigned(field(p, 'unrealized'), 4);
        const fees = $('res-fees'); if (fees) fees.textContent = Number(field(p, 'fees') || 0).toFixed(4);
      } catch (_) {}
    }

    // ---- Activity ----
    function shortTime(ts) {
      const d = new Date(ts);
      if (isNaN(d.getTime())) return '';
      return d.toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
    }

    function activityItem(icon, text, time, cls) {
      const li = document.createElement('li');
      li.className = 'activity-item ' + (cls || '');
      const ti = document.createElement('span');
      ti.className = 'activity-time';
      ti.textContent = shortTime(time);
      const ic = document.createElement('span');
      ic.className = 'activity-icon';
      ic.textContent = icon;
      const tx = document.createElement('span');
      tx.textContent = text;
      li.appendChild(ti);
      li.appendChild(ic);
      li.appendChild(tx);
      return li;
    }

    async function loadActivity() {
      const list = $('activity-list');
      if (!list) return;
      try {
        const [trRes, decRes] = await Promise.all([
          api('/trades?limit=20'),
          api('/decisions?limit=5'),
        ]);
        const trades = trRes.ok ? ((await trRes.json()).trades || []) : [];
        const decisions = decRes.ok ? ((await decRes.json()).decisions || []) : [];
        const items = [];
        (Array.isArray(trades) ? trades : []).forEach((t) => {
          const side = String(field(t, 'side') || '').toUpperCase();
          const price = Number(field(t, 'price') || 0);
          const qty = Number(field(t, 'qty') || 0);
          const sym = field(t, 'symbol') || '';
          const bot = field(t, 'botID') || field(t, 'botId') || field(t, 'BotID') || '';
          const ts = field(t, 'ts') || field(t, 'TS');
          const buy = side === 'BUY';
          items.push({
            time: ts,
            html: activityItem(buy ? '🟢' : '🔴',
              'Bot ' + bot + ' ' + (buy ? 'bought' : 'sold') + ' ' + qty.toFixed(4) + ' ' + sym + ' at $' + price.toFixed(2),
              ts, buy ? 'act-buy' : 'act-sell'),
          });
        });
        (Array.isArray(decisions) ? decisions : []).forEach((d) => {
          const ts = field(d, 'ts') || field(d, 'TS');
          const summary = field(d, 'summary') || field(d, 'Summary') || '';
          const action = field(d, 'action') || field(d, 'Action') || '';
          items.push({
            time: ts,
            html: activityItem('🤖', 'Assistant: ' + summary + (action ? ' (' + action + ')' : ''), ts, 'act-agent'),
          });
        });
        items.sort((a, b) => new Date(b.time).getTime() - new Date(a.time).getTime());
        list.innerHTML = '';
        if (!items.length) {
          const li = document.createElement('li');
          li.className = 'muted';
          li.textContent = 'No activity yet. Start a bot or ask the assistant.';
          list.appendChild(li);
          return;
        }
        items.slice(0, 12).forEach((it) => list.appendChild(it.html));
      } catch (_) {}
    }

    // ---- Market chart ----
    const chartState = {
      symbols: [],
      extra: [],
      selected: localStorage.getItem('gullveig.chart.symbol') || '',
      interval: localStorage.getItem('gullveig.chart.interval') || '5m',
      chart: null,
      orders: [],
      lastData: null,
    };

    function allSymbols() {
      const seen = new Set();
      const out = [];
      [].concat(chartState.symbols, chartState.extra, chartState.selected ? [chartState.selected] : []).forEach((s) => {
        const sym = String(s || '').toUpperCase();
        if (sym && !seen.has(sym)) {
          seen.add(sym);
          out.push(sym);
        }
      });
      return out;
    }

    function renderChips() {
      const box = $('pair-chips');
      if (!box) return;
      box.innerHTML = '';
      allSymbols().forEach((sym) => {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'pair-chip' + (sym === chartState.selected ? ' active' : '');
        b.textContent = sym;
        b.dataset.symbol = sym;
        b.addEventListener('click', () => {
          chartState.selected = sym;
          localStorage.setItem('gullveig.chart.symbol', sym);
          renderChips();
          loadChartData();
        });
        box.appendChild(b);
      });
    }

    function renderIntervalButtons() {
      document.querySelectorAll('#interval-buttons button').forEach((b) => {
        b.classList.toggle('active', b.dataset.interval === chartState.interval);
      });
    }

    async function loadSymbols() {
      try {
        const [sRes, bRes] = await Promise.all([api('/symbols'), api('/bots')]);
        if (sRes.ok) chartState.symbols = (await sRes.json()).symbols || [];
        if (bRes.ok) {
          const bots = (await bRes.json()).bots || [];
          bots.forEach((b) => {
            const sym = field(b, 'symbol');
            if (sym && !chartState.symbols.includes(sym)) chartState.symbols.push(sym);
          });
        }
      } catch (_) {}
      try {
        const raw = localStorage.getItem('gullveig.chart.extra');
        const arr = raw ? JSON.parse(raw) : [];
        if (Array.isArray(arr)) chartState.extra = arr.map((s) => String(s).toUpperCase()).filter(Boolean);
      } catch (_) {}
      const pairs = allSymbols();
      if (!chartState.selected || !pairs.includes(chartState.selected)) {
        chartState.selected = pairs[0] || 'ETHUSDT';
      }
      renderChips();
      renderIntervalButtons();
    }

    function nearestIdx(xs, t) {
      let lo = 0, hi = xs.length - 1;
      if (t <= xs[0]) return 0;
      if (t >= xs[hi]) return hi;
      while (lo < hi) {
        const mid = (lo + hi) >> 1;
        if (xs[mid] < t) lo = mid + 1;
        else hi = mid;
      }
      return lo;
    }

    function drawOrderLines(u, orders) {
      try {
        const ctx = u.ctx;
        const yMin = u.scales.y.min, yMax = u.scales.y.max;
        if (!Number.isFinite(yMin) || !Number.isFinite(yMax)) return;
        const left = u.bbox.left, top = u.bbox.top, width = u.bbox.width;
        ctx.save();
        ctx.font = '11px system-ui, sans-serif';
        ctx.lineWidth = 1;
        ctx.setLineDash([4, 4]);
        orders.forEach((o) => {
          const price = Number(o.price);
          if (!(price >= yMin && price <= yMax)) return;
          const y = u.valToPos(price, 'y');
          if (!Number.isFinite(y)) return;
          const buy = o.side === 'BUY';
          ctx.strokeStyle = buy ? 'rgba(74,222,128,0.65)' : 'rgba(248,113,113,0.65)';
          ctx.beginPath();
          ctx.moveTo(left, y);
          ctx.lineTo(left + width, y);
          ctx.stroke();
          ctx.fillStyle = buy ? '#4ade80' : '#f87171';
          ctx.fillText((buy ? 'B ' : 'S ') + price.toFixed(2), left + 6, Math.max(top + 10, y - 3));
        });
        ctx.restore();
      } catch (_) {}
    }

    async function loadChartData() {
      const el = $('chart');
      const errEl = $('chart-error');
      if (!el) return;
      if (errEl) errEl.textContent = '';
      const sym = chartState.selected;
      const iv = chartState.interval;
      try {
        const url = '/chart-data?symbol=' + encodeURIComponent(sym) + '&interval=' + encodeURIComponent(iv) + '&limit=200';
        const res = await api(url);
        if (!res.ok) {
          let msg = 'Could not load price data (HTTP ' + res.status + ')';
          try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
          if (errEl) errEl.textContent = msg;
          return;
        }
        const data = await res.json();
        const klines = (data.klines || []).map((k) => ({
          time: new Date(field(k, 'time') || field(k, 'OpenTime')).getTime() / 1000,
          close: Number(field(k, 'close') ?? field(k, 'Close')),
        })).filter((k) => Number.isFinite(k.time) && Number.isFinite(k.close));
        klines.sort((a, b) => a.time - b.time);
        if (!klines.length) {
          if (errEl) errEl.textContent = 'No price data for ' + sym;
          return;
        }
        const xs = klines.map((k) => k.time);
        const ys = klines.map((k) => k.close);
        const buys = new Array(xs.length).fill(null);
        const sells = new Array(xs.length).fill(null);
        const trades = (data.trades || []).map((t) => ({
          time: new Date(field(t, 'time')).getTime() / 1000,
          side: String(field(t, 'side') || '').toUpperCase(),
          price: Number(field(t, 'price') || 0),
        })).filter((t) => Number.isFinite(t.time) && t.price > 0);
        trades.forEach((t) => {
          const idx = nearestIdx(xs, t.time);
          if (t.side === 'BUY') buys[idx] = t.price;
          else if (t.side === 'SELL') sells[idx] = t.price;
        });
        const orders = (data.orders || []).map((o) => ({
          side: String(field(o, 'side') || '').toUpperCase(),
          price: Number(field(o, 'price') || 0),
          qty: Number(field(o, 'qty') || 0),
          botId: field(o, 'botId') || field(o, 'BotID') || '',
        })).filter((o) => o.price > 0);
        chartState.orders = orders;
        chartState.lastData = { xs, ys, buys, sells, orders, symbol: sym, interval: iv };

        const label = $('chart-symbol-label');
        if (label) label.textContent = sym + ' · ' + iv;
        const last = ys[ys.length - 1];
        const first = ys[0];
        const priceEl = $('chart-price');
        if (priceEl) priceEl.textContent = '$' + last.toFixed(2);
        const changeEl = $('chart-change');
        if (changeEl) {
          const pct = first ? ((last - first) / first) * 100 : 0;
          changeEl.textContent = (pct >= 0 ? '+' : '') + pct.toFixed(2) + '%';
          changeEl.className = pct < 0 ? 'neg' : 'pos';
        }

        if (!window.uPlot) return;
        if (chartState.chart) {
          try { chartState.chart.destroy(); } catch (_) {}
          chartState.chart = null;
        }
        el.innerHTML = '';
        const width = el.clientWidth || 800;
        const opts = {
          width,
          height: 320,
          scales: { x: { time: true } },
          series: [
            {},
            { label: 'Price', stroke: '#93c5fd', width: 1.5 },
            { label: 'Buy', stroke: '#4ade80', width: 0, show: true, points: { show: true, size: 8, fill: '#4ade80', stroke: '#14532d' } },
            { label: 'Sell', stroke: '#f87171', width: 0, show: true, points: { show: true, size: 8, fill: '#f87171', stroke: '#7f1d1d' } },
          ],
          hooks: { draw: [function (u) { drawOrderLines(u, orders); }] },
        };
        chartState.chart = new window.uPlot(opts, [xs, ys, buys, sells], el);
      } catch (e) {
        if (errEl) errEl.textContent = e.message || String(e);
      }
    }

    const addPairForm = $('add-pair-form');
    if (addPairForm) {
      addPairForm.addEventListener('submit', (e) => {
        e.preventDefault();
        const inp = $('add-pair-input');
        const sym = ((inp && inp.value) || '').trim().toUpperCase().replace('/', '');
        if (!/^[A-Z0-9]{4,24}$/.test(sym)) return;
        if (!chartState.extra.includes(sym) && !chartState.symbols.includes(sym)) {
          chartState.extra.push(sym);
          localStorage.setItem('gullveig.chart.extra', JSON.stringify(chartState.extra));
        }
        chartState.selected = sym;
        localStorage.setItem('gullveig.chart.symbol', sym);
        if (inp) inp.value = '';
        renderChips();
        loadChartData();
      });
    }
    document.querySelectorAll('#interval-buttons button').forEach((b) => {
      b.addEventListener('click', () => {
        chartState.interval = b.dataset.interval || '5m';
        localStorage.setItem('gullveig.chart.interval', chartState.interval);
        renderIntervalButtons();
        loadChartData();
      });
    });
    window.addEventListener('resize', () => {
      if (chartState.chart) {
        const el = $('chart');
        if (el) chartState.chart.setSize({ width: el.clientWidth || 800, height: 320 });
      }
    });

    window.__overview = {
      refresh: refreshAll,
      openWizard,
      chartState,
      submitWizard,
    };

    loadSymbols().then(loadChartData);
    updateResults();
    loadActivity();
    setInterval(loadActivity, 10000);
    setInterval(updateResults, 5000);
    setInterval(() => { if (!document.hidden) loadChartData(); }, 15000);
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
