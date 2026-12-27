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
      const show = { grid: ['w-grid', 'w-protect'], grid_guarded: ['w-grid', 'w-protect', 'w-guard'], dca: ['w-dca'], momentum: ['w-mom'] }[preset] || ['w-grid', 'w-protect'];
      ['w-grid', 'w-protect', 'w-guard', 'w-dca', 'w-mom'].forEach((cls) => {
        document.querySelectorAll('.wizard-grid label.' + cls).forEach((el) => {
          el.style.display = show.includes(cls) ? '' : 'none';
        });
      });
    }

    function selectedBaseAsset() {
      const sel = $('wizard-symbol');
      if (!sel) return '';
      const opt = sel.options && sel.selectedIndex >= 0 ? sel.options[sel.selectedIndex] : null;
      return (opt && opt.dataset && opt.dataset.base) || sel.value || '';
    }

    async function refreshBaseHint() {
      const base = selectedBaseAsset();
      const label = $('wizard-base-label');
      if (label) label.textContent = base || 'coin';
      const hint = $('wizard-base-hint');
      if (!hint) return;
      if (!base) {
        hint.textContent = 'Choose a trading pair.';
        return;
      }
      try {
        const res = await api('/budget');
        if (!res.ok) throw new Error('budget unavailable');
        const data = await res.json();
        const rows = Array.isArray(data.baseBalances) ? data.baseBalances : [];
        const row = rows.find((r) => String(field(r, 'asset') || '').toUpperCase() === base.toUpperCase());
        if (row) {
          hint.textContent = 'Available ' + base + ': ' + Number(field(row, 'available') || 0).toFixed(6) +
            ' (reserved by bots: ' + Number(field(row, 'reserved') || 0).toFixed(6) + ')';
        } else {
          hint.textContent = 'No ' + base + ' balance is configured in the daemon.';
        }
      } catch (_) {
        hint.textContent = 'Available ' + base + ' balance is checked when the bot starts.';
      }
    }

    function openWizard() {
      if (!wizard) return;
      wizard.hidden = false;
      selectPreset($('wizard-strategy') ? $('wizard-strategy').value : 'grid');
      const err = $('wizard-error');
      if (err) err.textContent = '';
      refreshBaseHint();
      const sym = $('wizard-symbol');
      if (sym) setTimeout(() => sym.focus(), 30);
    }

    const wizardSymbol = $('wizard-symbol');
    if (wizardSymbol) wizardSymbol.addEventListener('change', refreshBaseHint);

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
        params.maxLoss = numVal('w-maxLoss', 300);
        params.maxLossPct = numVal('w-maxLossPct', 10);
        params.maxShifts = numVal('w-maxShifts', 10);
        params.pauseDuration = numVal('w-pauseDurationMin', 15) * 60;
        params.priceChangeThreshold = numVal('w-priceChangeThresholdPct', 0.3) / 100;
        params.shiftThresholdMultiplier = numVal('w-shiftThresholdMultiplier', 3);
        params.minShiftInterval = numVal('w-minShiftInterval', 60);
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
        const botId = stopBot.dataset.bot || '';
        if (!window.confirm('Stop bot ' + botId + '? Its open orders will be cancelled and the bot will be archived.')) return;
        stopBot.disabled = true;
        try {
          await api('/bots/' + encodeURIComponent(stopBot.dataset.bot), { method: 'DELETE' });
        } finally {
          refreshAll();
        }
        return;
      }
      if (t.closest('.js-stop-all')) {
        if (!window.confirm('Stop all bots, cancel every open order, and pause trading (kill switch)?')) return;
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
        return;
      }
      if (t.closest('#review-stop')) {
        const btn = t.closest('#review-stop');
        if (btn.disabled) return;
        btn.disabled = true;
        const statusEl = $('review-status');
        if (statusEl) statusEl.textContent = 'Stopping active analysis…';
        try {
          const res = await api('/agent/review/stop', { method: 'POST', body: '{}' });
          if (!res.ok) {
            let msg = 'Could not stop the review (HTTP ' + res.status + ')';
            try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
            if (statusEl) statusEl.textContent = msg;
          }
        } catch (e) {
          if (statusEl) statusEl.textContent = e.message || String(e);
        } finally {
          btn.disabled = false;
          setTimeout(loadOpportunities, 300);
          setTimeout(loadOpportunities, 1200);
          setTimeout(loadOpportunities, 3000);
        }
        return;
      }
      if (t.closest('#review-now')) {
        const btn = t.closest('#review-now');
        if (btn.disabled) return;
        btn.disabled = true;
        const statusEl = $('review-status');
        if (statusEl) statusEl.textContent = 'Review requested…';
        try {
          const res = await api('/agent/review/run', { method: 'POST', body: '{}' });
          if (!res.ok) {
            let msg = 'Could not start a review (HTTP ' + res.status + ')';
            try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
            if (statusEl) statusEl.textContent = msg;
          }
        } catch (e) {
          if (statusEl) statusEl.textContent = e.message || String(e);
        } finally {
          btn.disabled = false;
          setTimeout(loadOpportunities, 500);
          setTimeout(loadOpportunities, 1500);
          setTimeout(loadOpportunities, 3500);
        }
        return;
      }
      const dismissWatch = t.closest('.js-dismiss-watch');
      if (dismissWatch) {
        const id = dismissWatch.dataset.plan || '';
        const msg = (dismissWatch.dataset.running === '1')
          ? 'Close this watch plan tile? The linked bot keeps running.'
          : 'Close this watch plan tile?';
        if (!window.confirm(msg)) return;
        dismissWatch.disabled = true;
        try {
          const res = await api('/watch-plans/' + encodeURIComponent(id), {
            method: 'DELETE',
            body: JSON.stringify({ reason: 'dismissed from dashboard' }),
          });
          if (!res.ok) {
            let err = 'Could not close the watch plan (HTTP ' + res.status + ')';
            try { const d = await res.json(); if (d.error) err = d.error; } catch (_) {}
            window.alert(err);
          }
        } catch (e) {
          window.alert(e.message || String(e));
        } finally {
          loadOpportunities();
        }
        return;
      }
      const startWatch = t.closest('.js-start-watch');
      if (startWatch) {
        const id = startWatch.dataset.plan || '';
        startWatch.disabled = true;
        try {
          const res = await api('/watch-plans/' + encodeURIComponent(id) + '/start', { method: 'POST', body: '{}' });
          if (!res.ok) {
            let msg = 'Could not start the bot (HTTP ' + res.status + ')';
            try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
            window.alert(msg);
          }
        } catch (e) {
          window.alert(e.message || String(e));
        } finally {
          loadOpportunities();
          refreshAll();
        }
        return;
      }
      const cancelWatch = t.closest('.js-cancel-watch');
      if (cancelWatch) {
        const id = cancelWatch.dataset.plan || '';
        if (!window.confirm('Cancel and close this watch plan? The system will stop waiting for these conditions.')) return;
        cancelWatch.disabled = true;
        try {
          await api('/watch-plans/' + encodeURIComponent(id), {
            method: 'DELETE',
            body: JSON.stringify({ reason: 'cancelled from dashboard' }),
          });
        } finally {
          loadOpportunities();
        }
        return;
      }
    });

    // ---- Waiting for opportunity (watch plans + periodic review) ----
    function fmtLocal(ts) {
      const d = new Date(ts);
      if (isNaN(d.getTime()) || d.getFullYear() < 2000) return '';
      return d.toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
    }

    function prettyStrategy(name) {
      const map = { grid: 'Grid', grid_guarded: 'Guarded grid', dca: 'DCA + take-profit', momentum: 'Momentum' };
      return map[name] || String(name || 'Strategy');
    }

    function watchStatusInfo(status) {
      const map = {
        watching: { label: 'Watching', cls: 'neutral' },
        ready: { label: 'Ready for review', cls: 'ok' },
        started: { label: 'Bot started', cls: 'ok' },
        expired: { label: 'Expired', cls: 'warn' },
        cancelled: { label: 'Cancelled', cls: 'neutral' },
        ended: { label: 'Bot ended', cls: 'warn' },
        blocked: { label: 'Blocked', cls: 'crit' },
      };
      return map[status] || { label: String(status || 'Unknown'), cls: 'neutral' };
    }

    function approvalLabel(mode) {
      const map = { agent_review: 'Assistant review', notify: 'Notify only' };
      return map[mode] || String(mode || '');
    }

    function renderWatchItem(plan) {
      const li = document.createElement('li');
      li.className = 'watch-item';
      li.dataset.planId = plan.id || '';

      const head = document.createElement('div');
      head.className = 'watch-item-head';
      const title = document.createElement('span');
      title.className = 'watch-title';
      title.textContent = (plan.symbol || '') + ' · ' + prettyStrategy(plan.strategy);
      head.appendChild(title);
      const info = watchStatusInfo(plan.status);
      const badge = document.createElement('span');
      badge.className = 'badge ' + info.cls;
      badge.textContent = info.label;
      head.appendChild(badge);
      const idEl = document.createElement('span');
      idEl.className = 'watch-id';
      idEl.textContent = plan.id || '';
      head.appendChild(idEl);
      const closeBtn = document.createElement('button');
      closeBtn.type = 'button';
      closeBtn.className = 'watch-close js-dismiss-watch';
      closeBtn.dataset.plan = plan.id || '';
      closeBtn.dataset.running = plan.status === 'started' ? '1' : '';
      closeBtn.title = plan.status === 'started' ? 'Close tile (bot keeps running)' : 'Close watch plan';
      closeBtn.setAttribute('aria-label', 'Close watch plan');
      closeBtn.textContent = '×';
      head.appendChild(closeBtn);
      li.appendChild(head);

      if (plan.progress) {
        const progress = document.createElement('p');
        progress.className = 'watch-progress';
        progress.textContent = 'Watcher: ' + plan.progress;
        li.appendChild(progress);
      }
      if (plan.error) {
        const err = document.createElement('p');
        err.className = 'watch-reason';
        err.style.color = '#fca5a5';
        err.textContent = 'Error: ' + plan.error;
        li.appendChild(err);
      }
      const reasonText = plan.reason ? 'Waiting for: ' + plan.reason : '';
      if (reasonText) {
        const reason = document.createElement('p');
        reason.className = 'watch-reason';
        reason.textContent = reasonText;
        li.appendChild(reason);
      }

      const meta = document.createElement('div');
      meta.className = 'watch-meta';
      const addMeta = (text) => {
        if (!text) return;
        const span = document.createElement('span');
        span.textContent = text;
        meta.appendChild(span);
      };
      const budgetParts = [];
      if (Number(plan.budgetQuote) > 0) budgetParts.push(Number(plan.budgetQuote).toFixed(2) + ' USDT');
      if (Number(plan.budgetBase) > 0) budgetParts.push(Number(plan.budgetBase).toFixed(4) + ' base');
      addMeta(budgetParts.length ? 'Budget: ' + budgetParts.join(' + ') : '');
      addMeta('Decision: ' + approvalLabel(plan.approvalMode));
      addMeta(plan.expiresAt ? 'Expires: ' + fmtLocal(plan.expiresAt) : '');
      addMeta(plan.lastCheckedAt ? 'Last checked: ' + fmtLocal(plan.lastCheckedAt) : '');
      if (meta.childNodes.length) li.appendChild(meta);

      const actions = document.createElement('div');
      actions.className = 'watch-actions';
      const dismissBtn = () => {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'small js-dismiss-watch';
        b.dataset.plan = plan.id || '';
        b.dataset.running = plan.status === 'started' ? '1' : '';
        b.textContent = 'Dismiss';
        return b;
      };
      if (plan.status === 'started' && plan.botId) {
        const link = document.createElement('a');
        link.className = 'btn-link';
        link.href = '/ui/bots/' + encodeURIComponent(plan.botId);
        link.textContent = 'Open bot ' + plan.botId;
        actions.appendChild(link);
      }
      if (['watching', 'ready', 'blocked'].includes(plan.status)) {
        const startBtn = document.createElement('button');
        startBtn.type = 'button';
        startBtn.className = 'small js-start-watch';
        startBtn.dataset.plan = plan.id || '';
        startBtn.textContent = 'Start now';
        actions.appendChild(startBtn);
        const cancelBtn = document.createElement('button');
        cancelBtn.type = 'button';
        cancelBtn.className = 'small danger js-cancel-watch';
        cancelBtn.dataset.plan = plan.id || '';
        cancelBtn.textContent = 'Cancel';
        actions.appendChild(cancelBtn);
      } else if (['started', 'ended', 'expired', 'cancelled'].includes(plan.status)) {
        actions.appendChild(dismissBtn());
      }
      if (actions.childNodes.length) li.appendChild(actions);
      return li;
    }

    function renderReviewStatus(review) {
      const nextEl = $('review-next');
      const statusEl = $('review-status');
      const btn = $('review-now');
      const stopBtn = $('review-stop');
      if (!review) {
        if (nextEl) nextEl.textContent = 'Next assistant review: —';
        if (statusEl) statusEl.textContent = '';
        if (btn) btn.disabled = false;
        if (stopBtn) stopBtn.hidden = true;
        return;
      }
      const settings = review.settings || {};
      const activeRun = review.activeRun || null;
      const running = !!review.running || !!activeRun;
      const activeModel = activeRun && (activeRun.model || activeRun.modelId) ? (activeRun.model || activeRun.modelId) : '';
      if (btn) btn.disabled = running;
      if (stopBtn) {
        stopBtn.hidden = !running;
        if (!running) stopBtn.disabled = false;
      }
      if (nextEl) {
        if (running) nextEl.textContent = 'Assistant review running…';
        else if (settings.enabled === false) nextEl.textContent = 'Scheduled assistant reviews are paused';
        else nextEl.textContent = 'Next assistant review: ' + (fmtLocal(review.nextReviewAt) || '—');
      }
      if (!statusEl) return;
      if (running) {
        statusEl.textContent = activeModel
          ? 'Reviewing with ' + activeModel + '…'
          : 'The assistant is reviewing the market and watch plans…';
        statusEl.title = activeRun && activeRun.sessionId ? 'Session ' + activeRun.sessionId : '';
        return;
      }
      const parts = [];
      const lastModel = review.lastModel || (review.history && review.history[0] && review.history[0].model) || '';
      if (review.lastFinishedAt) {
        const statusLabel = review.lastStatus === 'stopped' ? 'stopped by user' : (review.lastStatus || '');
        parts.push('Last review: ' + fmtLocal(review.lastFinishedAt) + (statusLabel ? ' (' + statusLabel + ')' : ''));
      }
      if (lastModel) parts.push('Model: ' + lastModel);
      if (review.lastError) parts.push('Error: ' + review.lastError);
      else if (review.lastResponse) parts.push(review.lastResponse.slice(0, 220));
      const maxPerDay = review.maxPerDay || settings.maxPerDay || '—';
      parts.push('Reviews today: ' + (Number(review.countToday) || 0) + '/' + maxPerDay);
      statusEl.textContent = parts.join(' · ');
      statusEl.title = review.lastResponse || review.lastError || '';
    }

    function renderWatchLog(entries) {
      const listEl = $('watch-log-list');
      const countEl = $('watch-log-count');
      if (!listEl) return;
      const rows = Array.isArray(entries) ? entries : [];
      if (countEl) countEl.textContent = rows.length ? String(rows.length) : '';
      listEl.innerHTML = '';
      if (!rows.length) {
        const li = document.createElement('li');
        li.className = 'muted';
        li.textContent = 'No watcher or scheduler events yet.';
        listEl.appendChild(li);
        return;
      }
      rows.forEach((entry) => {
        const li = document.createElement('li');
        if (entry.level === 'error') li.classList.add('log-error');
        else if (entry.level === 'warn') li.classList.add('log-warn');
        const time = document.createElement('span');
        time.className = 'watch-log-time';
        time.textContent = shortTime(entry.time);
        const body = document.createElement('span');
        const actor = document.createElement('b');
        actor.textContent = (entry.actor || 'watcher') + ': ';
        body.appendChild(actor);
        const event = document.createElement('span');
        event.className = 'watch-log-event';
        event.textContent = entry.event || '';
        body.appendChild(event);
        if (entry.planId) {
          const pid = document.createElement('span');
          pid.className = 'watch-log-plan';
          pid.textContent = ' ' + entry.planId;
          body.appendChild(pid);
        }
        if (entry.detail) {
          const detail = document.createElement('span');
          detail.className = 'watch-log-detail';
          detail.textContent = ' — ' + entry.detail;
          body.appendChild(detail);
        }
        if (entry.snapshot) {
          const s = entry.snapshot;
          const snap = document.createElement('span');
          snap.className = 'watch-log-snap';
          snap.textContent = ' [' + [s.regime, 'atr=' + Number(s.atr || 0).toFixed(2), 'trend=' + Number(s.trendPct || 0).toFixed(2) + '%', 'volPctl=' + Math.round(Number(s.volPercentile || 0) * 100) + '%'].filter(Boolean).join(' ') + ']';
          body.appendChild(snap);
        }
        li.appendChild(time);
        li.appendChild(body);
        listEl.appendChild(li);
      });
    }

    async function loadOpportunities() {
      const list = $('watch-list');
      if (!list) return;
      try {
        const [plansRes, reviewRes, logRes] = await Promise.all([
          api('/watch-plans'),
          api('/agent/review').catch(() => null),
          api('/watch/log?limit=25').catch(() => null),
        ]);
        const planData = plansRes && plansRes.ok ? await plansRes.json() : { plans: [] };
        const plans = Array.isArray(planData.plans) ? planData.plans : [];
        if (reviewRes && reviewRes.ok) renderReviewStatus(await reviewRes.json());
        else renderReviewStatus(null);
        if (logRes && logRes.ok) renderWatchLog((await logRes.json()).entries || []);
        list.innerHTML = '';
        if (!plans.length) {
          const empty = document.createElement('li');
          empty.className = 'watch-empty';
          empty.textContent = 'Nothing on watch right now. When the assistant decides to wait for better market conditions, its watch plan appears here.';
          list.appendChild(empty);
          return;
        }
        plans.slice().sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime())
          .forEach((plan) => list.appendChild(renderWatchItem(plan)));
      } catch (_) {}
    }

    function refreshAll() {
      if (window.htmx) window.htmx.trigger(document.body, 'refresh');
      updateResults();
      loadActivity();
      loadChartData();
      loadOpportunities();
    }

    // ---- Results (portfolio statistics in USDT) ----
    let resultsPeriod = localStorage.getItem('gullveig.results.period') || 'all';
    if (!['24h', '7d', '30d', 'all'].includes(resultsPeriod)) resultsPeriod = 'all';

    function periodLabel(p) {
      if (p === '24h') return '24h';
      if (p === '7d') return '7 days';
      if (p === '30d') return '30 days';
      return 'Since start';
    }

    function baselineSourceLabel(src) {
      if (src === 'auto') return 'automatic';
      if (src === 'manual') return 'manual';
      if (src === 'rebase') return 'rebased';
      return src || '';
    }

    function markPeriodButtons() {
      document.querySelectorAll('#res-periods button[data-period]').forEach((b) => {
        b.classList.toggle('active', b.dataset.period === resultsPeriod);
      });
    }

    function renderSparkline(points) {
      const host = $('res-sparkline');
      if (!host) return;
      host.innerHTML = '';
      const pts = Array.isArray(points) ? points : [];
      if (pts.length < 2) return;
      const W = 280, H = 48, pad = 3;
      const values = pts.map((p) => Number(p.total) || 0);
      let lo = Math.min(...values), hi = Math.max(...values);
      if (hi === lo) { hi += 1; lo -= 1; }
      const n = pts.length;
      const coords = values.map((v, i) => {
        const x = pad + (n === 1 ? 0 : i * (W - pad * 2) / (n - 1));
        const y = H - pad - ((v - lo) / (hi - lo)) * (H - pad * 2);
        return x.toFixed(1) + ',' + y.toFixed(1);
      }).join(' ');
      const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
      svg.setAttribute('viewBox', '0 0 ' + W + ' ' + H);
      svg.setAttribute('preserveAspectRatio', 'none');
      svg.setAttribute('class', 'results-sparkline-svg');
      const poly = document.createElementNS('http://www.w3.org/2000/svg', 'polyline');
      poly.setAttribute('points', coords);
      poly.setAttribute('fill', 'none');
      poly.setAttribute('stroke', values[values.length - 1] >= values[0] ? '#4ade80' : '#f87171');
      poly.setAttribute('stroke-width', '2');
      poly.setAttribute('stroke-linejoin', 'round');
      poly.setAttribute('stroke-linecap', 'round');
      svg.appendChild(poly);
      const baseline = pts[0];
      if (baseline && Number(baseline.total) >= lo && Number(baseline.total) <= hi) {
        const y = H - pad - ((Number(baseline.total) - lo) / (hi - lo)) * (H - pad * 2);
        const line = document.createElementNS('http://www.w3.org/2000/svg', 'line');
        line.setAttribute('x1', String(pad));
        line.setAttribute('x2', String(W - pad));
        line.setAttribute('y1', y.toFixed(1));
        line.setAttribute('y2', y.toFixed(1));
        line.setAttribute('stroke', '#64748b');
        line.setAttribute('stroke-width', '1');
        line.setAttribute('stroke-dasharray', '3 3');
        svg.appendChild(line);
      }
      host.appendChild(svg);
    }

    function renderPortfolioStats(st, activeBots) {
      const cur = st.current || {};
      const base = st.baseline || null;
      const eq = Number(cur.total) || 0;
      const equityEl = $('res-equity');
      if (equityEl) equityEl.textContent = eq.toFixed(2) + ' USDT';
      const noteEl = $('res-equity-note');
      if (noteEl) {
        noteEl.textContent = (st.asOf ? fmtLocal(st.asOf) + ' · ' : '') +
          'cash ' + (Number(cur.quote) || 0).toFixed(2) + ' + assets ' + (Number(cur.baseValue) || 0).toFixed(2) + ' USDT';
      }
      setSigned($('res-total'), st.totalPnl, 2, ' USDT');
      setSigned($('res-return'), st.totalReturnPct, 2, '%');
      const baselineEl = $('res-baseline');
      if (baselineEl) {
        if (st.hasBaseline && base) {
          baselineEl.textContent = 'Started ' + (fmtLocal(base.startedAt) || '—') + ' at ' +
            Number(base.equity || 0).toFixed(2) + ' USDT (' + baselineSourceLabel(base.source) + ')';
        } else {
          baselineEl.textContent = 'Starting value will be recorded automatically on the first priced snapshot.';
        }
      }
      markPeriodButtons();
      const periodEl = $('res-period-change');
      if (periodEl) {
        periodEl.textContent = periodLabel(st.period || resultsPeriod) + ': ' +
          fmtSigned(st.periodPnl, 2) + ' USDT (' + fmtSigned(st.periodReturnPct, 2) + '%)';
        periodEl.classList.remove('pos', 'neg');
        const pp = Number(st.periodPnl) || 0;
        if (pp > 0) periodEl.classList.add('pos'); else if (pp < 0) periodEl.classList.add('neg');
      }
      const setVal = (id, text) => { const el = $(id); if (el) el.textContent = text; };
      setVal('res-initial', st.hasBaseline && base ? Number(base.equity || 0).toFixed(2) : '—');
      setVal('res-baseline-meta', st.hasBaseline && base ? baselineSourceLabel(base.source) + (base.note ? ' · ' + base.note : '') : 'not recorded yet');
      setVal('res-net', eq.toFixed(2));
      setVal('res-cash', (Number(cur.quote) || 0).toFixed(2));
      setVal('res-assets', (Number(cur.baseValue) || 0).toFixed(2));
      setVal('res-peak', (Number(st.peak) || 0).toFixed(2));
      setVal('res-peak-meta', st.peakAt ? 'at ' + fmtLocal(st.peakAt) : 'since start');
      setVal('res-drawdown', '-' + (Number(st.drawdown) || 0).toFixed(2) + ' (-' + (Number(st.drawdownPct) || 0).toFixed(2) + '%)');
      setVal('res-maxdd', '-' + (Number(st.maxDrawdown) || 0).toFixed(2) + ' (-' + (Number(st.maxDrawdownPct) || 0).toFixed(2) + '%)');
      setVal('res-maxdd-meta', st.maxDrawdownAt ? 'at ' + fmtLocal(st.maxDrawdownAt) : 'since start');
      const tr = st.trading;
      if (tr) {
        setVal('res-realized', fmtSigned(tr.realizedGross, 4));
        setVal('res-fees', Number(tr.fees || 0).toFixed(4));
      }
      if (activeBots) {
        setVal('res-unrealized', fmtSigned(field(activeBots, 'unrealized'), 4));
      }
      const unpriced = $('res-unpriced');
      if (unpriced) {
        const list = Array.isArray(cur.unpriced) ? cur.unpriced : [];
        if (!cur.priced) {
          unpriced.hidden = false;
          unpriced.textContent = 'Current snapshot is unpriced; showing the last priced values.';
        } else if (list.length) {
          unpriced.hidden = false;
          unpriced.textContent = 'Unpriced assets excluded: ' + list.join(', ');
        } else {
          unpriced.hidden = true;
          unpriced.textContent = '';
        }
      }
      renderSparkline(st.points || []);
    }

    function renderLegacyResults(p) {
      setSigned($('res-total'), field(p, 'totalPnL'), 2, ' USDT');
      setSigned($('res-return'), field(p, 'returnPct'), 2, '%');
      const net = $('res-net'); if (net) net.textContent = Number(field(p, 'totalNetWorth') || 0).toFixed(2);
      const init = $('res-initial'); if (init) init.textContent = Number(field(p, 'initialWorth') || 0).toFixed(2);
      const realized = $('res-realized'); if (realized) realized.textContent = fmtSigned(field(p, 'realized'), 4);
      const unreal = $('res-unrealized'); if (unreal) unreal.textContent = fmtSigned(field(p, 'unrealized'), 4);
      const fees = $('res-fees'); if (fees) fees.textContent = Number(field(p, 'fees') || 0).toFixed(4);
    }

    async function updateResults() {
      try {
        const [statsRes, portRes] = await Promise.all([
          api('/portfolio/stats?period=' + encodeURIComponent(resultsPeriod)).catch(() => null),
          api('/portfolio').catch(() => null),
        ]);
        const stats = statsRes && statsRes.ok ? await statsRes.json() : null;
        const p = portRes && portRes.ok ? await portRes.json() : null;
        if (stats) renderPortfolioStats(stats, p);
        else if (p) renderLegacyResults(p);
      } catch (_) {}
    }

    async function saveBaseline(addr) {
      const msgEl = $('res-baseline');
      const setErr = (text) => { if (msgEl) msgEl.textContent = text; };
      try {
        const res = await api('/portfolio/baseline', { method: 'PUT', body: JSON.stringify(addr) });
        if (!res.ok) {
          let msg = 'Could not update starting value (HTTP ' + res.status + ')';
          try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
          setErr(msg);
          return false;
        }
        updateResults();
        return true;
      } catch (e) {
        setErr(e.message || String(e));
        return false;
      }
    }

    document.querySelectorAll('#res-periods button[data-period]').forEach((b) => {
      b.addEventListener('click', () => {
        resultsPeriod = b.dataset.period || 'all';
        localStorage.setItem('gullveig.results.period', resultsPeriod);
        markPeriodButtons();
        updateResults();
      });
    });
    const baselineSaveBtn = $('res-baseline-save');
    if (baselineSaveBtn) {
      baselineSaveBtn.addEventListener('click', async () => {
        const input = $('res-baseline-input');
        const val = input ? parseFloat(input.value) : NaN;
        if (!Number.isFinite(val) || val <= 0) {
          const msgEl = $('res-baseline');
          if (msgEl) msgEl.textContent = 'Enter a starting value greater than 0 USDT.';
          return;
        }
        if (!window.confirm('Set portfolio starting value to ' + val.toFixed(2) + ' USDT?')) return;
        baselineSaveBtn.disabled = true;
        try { if (await saveBaseline({ equity: val, note: 'manual from dashboard' })) { if (input) input.value = ''; } }
        finally { baselineSaveBtn.disabled = false; }
      });
    }
    const baselineRebaseBtn = $('res-baseline-rebase');
    if (baselineRebaseBtn) {
      baselineRebaseBtn.addEventListener('click', async () => {
        if (!window.confirm('Use the current portfolio value as the new starting value?')) return;
        baselineRebaseBtn.disabled = true;
        try { await saveBaseline({ rebase: true, note: 'rebase from dashboard' }); }
        finally { baselineRebaseBtn.disabled = false; }
      });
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
        const [trRes, decRes, auRes] = await Promise.all([
          api('/trades?limit=20'),
          api('/decisions?limit=5'),
          api('/audit?limit=20').catch(() => null),
        ]);
        const trades = trRes.ok ? ((await trRes.json()).trades || []) : [];
        const decisions = decRes.ok ? ((await decRes.json()).decisions || []) : [];
        const audits = auRes && auRes.ok ? ((await auRes.json()).audit || []) : [];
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
        (Array.isArray(audits) ? audits : []).forEach((a) => {
          const action = String(field(a, 'action') || '');
          if (!action.startsWith('grid.') && !action.startsWith('guard.')) return;
          const detail = String(field(a, 'detail') || '');
          const ts = field(a, 'ts') || field(a, 'TS');
          const botId = detail.split(/\s+/)[0] || 'bot';
          const pm = detail.match(/price=([0-9.]+)/);
          const price = pm ? '$' + Number(pm[1]).toFixed(2) : '';
          const rm = detail.match(/reason=([^\s]+)/);
          const reason = rm ? rm[1].replace(/_/g, ' ') : '';
          let text = '';
          if (action === 'grid.shifted') text = 'Grid protection moved ' + botId + ' grid to ' + price + (reason ? ' (' + reason + ')' : '');
          else if (action === 'grid.paused') text = 'Grid protection paused ' + botId + (reason ? ' (' + reason + ')' : '') + (price ? ' at ' + price : '');
          else if (action === 'grid.resumed') text = 'Grid protection resumed ' + botId + (price ? ' at ' + price : '') + (reason ? ' (' + reason + ')' : '');
          else if (action === 'grid.recentered') text = 'Grid protection recentered ' + botId + (price ? ' at ' + price : '') + ' (manual)';
          else if (action === 'guard.paused') text = 'Market guard paused ' + botId + (price ? ' at ' + price : '');
          else if (action === 'guard.resumed') text = 'Market guard resumed ' + botId + (price ? ' at ' + price : '');
          if (text) items.push({ time: ts, html: activityItem('🛡️', text, ts, 'act-protect') });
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
      window: localStorage.getItem('gullveig.chart.bars') || '100',
      chart: null,
      abort: null,
      orders: [],
      lastData: null,
      dataKey: '',
      view: { xMin: 0, xMax: 0, yMin: 0, yMax: 0, fullXMin: 0, fullXMax: 0, zoomed: false },
      barSeconds: 60,
      resetAutoFit: null,
      showOrders: localStorage.getItem('gullveig.chart.orders') !== '0',
      showTrades: localStorage.getItem('gullveig.chart.trades') !== '0',
    };
    if (!['50', '100', '200', 'all'].includes(chartState.window)) chartState.window = '100';
    const showOrdersCb = $('chart-show-orders');
    const showTradesCb = $('chart-show-trades');
    if (showOrdersCb) showOrdersCb.checked = chartState.showOrders;
    if (showTradesCb) showTradesCb.checked = chartState.showTrades;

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
          if (chartState.selected !== sym) chartState.view.zoomed = false;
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

    function renderWindowButtons() {
      document.querySelectorAll('#window-buttons button[data-window]').forEach((b) => {
        b.classList.toggle('active', b.dataset.window === chartState.window);
      });
    }

    function updateScaleUi() {
      const btn = $('chart-autofit');
      const hint = $('chart-scale-hint');
      const zoomed = !!(chartState.view && chartState.view.zoomed);
      if (btn) {
        btn.classList.toggle('active', !zoomed);
        btn.textContent = zoomed ? 'Auto-fit ↺' : 'Auto-fit ✓';
        btn.setAttribute('aria-pressed', zoomed ? 'false' : 'true');
      }
      if (hint) hint.textContent = zoomed ? 'Zoomed · Y auto-fits to visible prices' : 'Auto-fit · Y fits visible prices';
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
      renderWindowButtons();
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

    function medianBarSeconds(xs) {
      if (!xs || xs.length < 2) return 60;
      const diffs = [];
      for (let i = 1; i < xs.length; i++) {
        const d = xs[i] - xs[i - 1];
        if (d > 0) diffs.push(d);
      }
      if (!diffs.length) return 60;
      diffs.sort((a, b) => a - b);
      return diffs[Math.floor(diffs.length / 2)];
    }

    function computeYRange(xs, ys, buys, sells, xMin, xMax) {
      let lo = Infinity, hi = -Infinity;
      const take = (v) => {
        if (Number.isFinite(v)) {
          if (v < lo) lo = v;
          if (v > hi) hi = v;
        }
      };
      for (let i = 0; i < xs.length; i++) {
        if (xs[i] < xMin || xs[i] > xMax) continue;
        take(ys[i]);
        take(buys[i]);
        take(sells[i]);
      }
      if (!Number.isFinite(lo) || !Number.isFinite(hi)) {
        for (let i = 0; i < xs.length; i++) {
          take(ys[i]);
          take(buys[i]);
          take(sells[i]);
        }
      }
      if (!Number.isFinite(lo) || !Number.isFinite(hi)) return [0, 1];
      if (hi - lo < 1e-9) {
        const d = Math.max(Math.abs(lo) * 0.005, 0.5);
        lo -= d;
        hi += d;
      }
      const pad = (hi - lo) * 0.08;
      return [lo - pad, hi + pad];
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
          ctx.strokeStyle = buy ? 'rgba(74,222,128,0.55)' : 'rgba(248,113,113,0.55)';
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

    function applyChartView(xMin, xMax, zoomed) {
      const d = chartState.lastData;
      const u = chartState.chart;
      if (!d || !chartState.view) return;
      const v = chartState.view;
      const fullSpan = Math.max(1e-9, v.fullXMax - v.fullXMin);
      const minSpan = Math.max(chartState.barSeconds * 2, fullSpan / 500);
      let span = Math.max(minSpan, Math.min(fullSpan, xMax - xMin));
      let lo = xMin, hi = xMax;
      if (hi - lo !== span) {
        const mid = (lo + hi) / 2;
        lo = mid - span / 2;
        hi = mid + span / 2;
      }
      if (lo < v.fullXMin) { lo = v.fullXMin; hi = lo + span; }
      if (hi > v.fullXMax) { hi = v.fullXMax; lo = hi - span; }
      v.xMin = lo;
      v.xMax = hi;
      v.zoomed = zoomed === undefined ? (span < fullSpan * 0.999 || Math.abs(lo - v.fullXMin) > 1e-6) : !!zoomed;
      const yr = computeYRange(d.xs, d.ys, d.buys, d.sells, v.xMin, v.xMax);
      v.yMin = yr[0];
      v.yMax = yr[1];
      if (u) {
        u.setScale('x', { min: v.xMin, max: v.xMax });
        u.setScale('y', { min: v.yMin, max: v.yMax });
        if (u.redraw) u.redraw(false);
      }
      updateScaleUi();
    }

    function resetChartAutoFit() {
      const v = chartState.view;
      if (!v) return;
      applyChartView(v.fullXMin, v.fullXMax, false);
    }
    chartState.resetAutoFit = resetChartAutoFit;

    function chartHeight(el) {
      const width = (el && el.clientWidth) || 800;
      return width < 600 ? 300 : 400;
    }

    function attachChartInteraction(chart, over) {
      if (chartState.abort) {
        try { chartState.abort.abort(); } catch (_) {}
      }
      const ac = new AbortController();
      chartState.abort = ac;
      const el = over || chart.over || chart.root;
      if (!el) return;

      el.addEventListener('wheel', (e) => {
        if (!chartState.view || !chartState.lastData) return;
        e.preventDefault();
        const rect = el.getBoundingClientRect();
        const frac = Math.max(0, Math.min(1, (e.clientX - rect.left) / Math.max(1, rect.width)));
        const v = chartState.view;
        const span = v.xMax - v.xMin;
        const anchor = v.xMin + span * frac;
        const factor = e.deltaY > 0 ? 1.18 : 0.84;
        const fullSpan = v.fullXMax - v.fullXMin;
        const newSpan = Math.max(chartState.barSeconds * 2, Math.min(fullSpan, span * factor));
        let lo = anchor - newSpan * frac;
        let hi = lo + newSpan;
        applyChartView(lo, hi, newSpan < fullSpan * 0.999);
      }, { passive: false, signal: ac.signal });

      let drag = null;
      el.addEventListener('mousedown', (e) => {
        if (e.button !== 0 || !chartState.view) return;
        const v = chartState.view;
        drag = { startX: e.clientX, xMin: v.xMin, xMax: v.xMax, width: el.clientWidth || 1 };
        e.preventDefault();
      }, { signal: ac.signal });
      window.addEventListener('mousemove', (e) => {
        if (!drag) return;
        const dx = e.clientX - drag.startX;
        if (Math.abs(dx) < 2) return;
        const v = chartState.view;
        const span = drag.xMax - drag.xMin;
        const dt = -(dx / Math.max(1, drag.width)) * span;
        let lo = drag.xMin + dt;
        let hi = drag.xMax + dt;
        if (lo < v.fullXMin) { lo = v.fullXMin; hi = lo + span; }
        if (hi > v.fullXMax) { hi = v.fullXMax; lo = hi - span; }
        applyChartView(lo, hi, true);
      }, { signal: ac.signal });
      window.addEventListener('mouseup', () => { drag = null; }, { signal: ac.signal });
      el.addEventListener('dblclick', (e) => {
        e.preventDefault();
        resetChartAutoFit();
      }, { signal: ac.signal });
    }

    async function loadChartData() {
      const el = $('chart');
      const errEl = $('chart-error');
      if (!el) return;
      if (errEl) errEl.textContent = '';
      const sym = chartState.selected;
      const iv = chartState.interval;
      const bars = chartState.window === 'all' ? 500 : (parseInt(chartState.window, 10) || 100);
      const fetchLimit = chartState.window === 'all' ? 500 : Math.max(200, bars);
      try {
        const url = '/chart-data?symbol=' + encodeURIComponent(sym) + '&interval=' + encodeURIComponent(iv) + '&limit=' + fetchLimit;
        const res = await api(url);
        if (!res.ok) {
          let msg = 'Could not load price data (HTTP ' + res.status + ')';
          try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
          if (errEl) errEl.textContent = msg;
          return;
        }
        const data = await res.json();
        const allKlines = (data.klines || []).map((k) => ({
          time: new Date(field(k, 'time') || field(k, 'OpenTime')).getTime() / 1000,
          close: Number(field(k, 'close') ?? field(k, 'Close')),
        })).filter((k) => Number.isFinite(k.time) && Number.isFinite(k.close));
        allKlines.sort((a, b) => a.time - b.time);
        if (!allKlines.length) {
          if (errEl) errEl.textContent = 'No price data for ' + sym;
          return;
        }
        const klines = chartState.window === 'all' ? allKlines : allKlines.slice(-bars);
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
        if (!chartState.showTrades) {
          buys.fill(null);
          sells.fill(null);
        }
        let orders = (data.orders || []).map((o) => ({
          side: String(field(o, 'side') || '').toUpperCase(),
          price: Number(field(o, 'price') || 0),
          qty: Number(field(o, 'qty') || 0),
          botId: field(o, 'botId') || field(o, 'BotID') || '',
        })).filter((o) => o.price > 0);
        if (!chartState.showOrders) orders = [];
        chartState.orders = orders;

        // Work out the visible time window and a padded Y range so the price
        // line always uses the chart height instead of looking squashed.
        const key = sym + '|' + iv + '|' + chartState.window;
        const sameContext = chartState.dataKey === key;
        chartState.barSeconds = medianBarSeconds(xs);
        const padX = chartState.barSeconds * 0.6;
        const fullXMin = xs[0] - padX;
        const fullXMax = xs[xs.length - 1] + padX;
        const prev = chartState.view || {};
        let xMin = fullXMin, xMax = fullXMax, zoomed = false;
        if (sameContext && prev.zoomed && prev.xMax > prev.xMin) {
          const fullSpan = fullXMax - fullXMin;
          const span = Math.min(fullSpan, prev.xMax - prev.xMin);
          xMin = Math.max(fullXMin, Math.min(prev.xMin, fullXMax - span));
          xMax = xMin + span;
          zoomed = span < fullSpan * 0.999 || Math.abs(xMin - fullXMin) > 1e-6;
        }
        const yr = computeYRange(xs, ys, buys, sells, xMin, xMax);
        chartState.view = {
          xMin, xMax, yMin: yr[0], yMax: yr[1],
          fullXMin, fullXMax, zoomed,
        };
        chartState.dataKey = key;
        chartState.lastData = { xs, ys, buys, sells, orders, symbol: sym, interval: iv, window: chartState.window };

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
        if (chartState.abort) {
          try { chartState.abort.abort(); } catch (_) {}
          chartState.abort = null;
        }
        if (chartState.chart) {
          try { chartState.chart.destroy(); } catch (_) {}
          chartState.chart = null;
        }
        el.innerHTML = '';
        const width = el.clientWidth || 800;
        const height = chartHeight(el);
        const opts = {
          width,
          height,
          legend: { show: false },
          cursor: { drag: { x: false, y: false, setScale: false } },
          scales: {
            x: { time: true, auto: false, range: () => [chartState.view.xMin, chartState.view.xMax] },
            y: { auto: false, range: () => [chartState.view.yMin, chartState.view.yMax] },
          },
          axes: [
            {
              stroke: '#8b93a1', font: '11px system-ui, sans-serif',
              grid: { stroke: 'rgba(148,163,184,0.10)', width: 1, dash: [4, 4] },
              ticks: { stroke: '#2a3444', width: 1, size: 4 },
            },
            {
              stroke: '#8b93a1', font: '11px system-ui, sans-serif', size: 68,
              grid: { stroke: 'rgba(148,163,184,0.13)', width: 1, dash: [4, 4] },
              ticks: { stroke: '#2a3444', width: 1, size: 4 },
            },
          ],
          series: [
            {},
            { label: 'Price', stroke: '#60a5fa', width: 2, fill: 'rgba(96,165,250,0.08)' },
            { label: 'Buy', stroke: '#4ade80', width: 0, show: true, points: { show: true, size: 8, fill: '#4ade80', stroke: '#14532d' } },
            { label: 'Sell', stroke: '#f87171', width: 0, show: true, points: { show: true, size: 8, fill: '#f87171', stroke: '#7f1d1d' } },
          ],
          hooks: { draw: [function (u) { drawOrderLines(u, orders); }] },
        };
        const chart = new window.uPlot(opts, [xs, ys, buys, sells], el);
        chartState.chart = chart;
        attachChartInteraction(chart, chart.over || chart.root);
        updateScaleUi();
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
        if (chartState.selected !== sym) chartState.view.zoomed = false;
        chartState.selected = sym;
        localStorage.setItem('gullveig.chart.symbol', sym);
        if (inp) inp.value = '';
        renderChips();
        loadChartData();
      });
    }
    document.querySelectorAll('#interval-buttons button').forEach((b) => {
      b.addEventListener('click', () => {
        if (chartState.interval !== b.dataset.interval) chartState.view.zoomed = false;
        chartState.interval = b.dataset.interval || '5m';
        localStorage.setItem('gullveig.chart.interval', chartState.interval);
        renderIntervalButtons();
        loadChartData();
      });
    });
    document.querySelectorAll('#window-buttons button[data-window]').forEach((b) => {
      b.addEventListener('click', () => {
        const w = b.dataset.window || '100';
        if (chartState.window !== w) chartState.view.zoomed = false;
        chartState.window = w;
        localStorage.setItem('gullveig.chart.bars', w);
        renderWindowButtons();
        loadChartData();
      });
    });
    if (showOrdersCb) {
      showOrdersCb.addEventListener('change', () => {
        chartState.showOrders = showOrdersCb.checked;
        localStorage.setItem('gullveig.chart.orders', showOrdersCb.checked ? '1' : '0');
        loadChartData();
      });
    }
    if (showTradesCb) {
      showTradesCb.addEventListener('change', () => {
        chartState.showTrades = showTradesCb.checked;
        localStorage.setItem('gullveig.chart.trades', showTradesCb.checked ? '1' : '0');
        loadChartData();
      });
    }
    const autofitBtn = $('chart-autofit');
    if (autofitBtn) {
      autofitBtn.addEventListener('click', () => {
        if (chartState.chart && chartState.lastData) resetChartAutoFit();
        else loadChartData();
      });
    }
    window.addEventListener('resize', () => {
      if (chartState.chart) {
        const el = $('chart');
        if (el) chartState.chart.setSize({ width: el.clientWidth || 800, height: chartHeight(el) });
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
    loadOpportunities();
    setInterval(loadActivity, 10000);
    setInterval(loadOpportunities, 5000);
    setInterval(updateResults, 5000);
    setInterval(() => { if (!document.hidden) loadChartData(); }, 15000);
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
