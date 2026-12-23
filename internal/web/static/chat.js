(function () {
  function init() {
    const panel = document.getElementById('chat-panel');
    if (!panel) return;
    const toggle = document.getElementById('chat-toggle');
    const closeBtn = document.getElementById('chat-close');
    const messagesEl = document.getElementById('chat-messages');
    const form = document.getElementById('chat-form');
    const input = document.getElementById('chat-input');
    const sendBtn = document.getElementById('chat-send');
    const stopBtn = document.getElementById('chat-stop');
    const statusEl = document.getElementById('chat-status');
    const modelSel = document.getElementById('chat-model');
    const permEl = document.getElementById('chat-permissions');
    const latestBtn = document.getElementById('chat-latest');
    const resetBtn = document.getElementById('chat-reset');
    const exportBtn = document.getElementById('chat-export');
    const contextEl = document.getElementById('chat-context');
    const quickEl = document.getElementById('chat-quick');
    const runBanner = document.getElementById('chat-run-banner');
    const runText = document.getElementById('chat-run-text');
    const bannerStop = document.getElementById('chat-banner-stop');
    const currentModelEl = document.getElementById('chat-current-model');

    let state = {
      available: false, streaming: false, models: [], selectedModel: null,
      activeRun: null, localRunId: '', localRunModel: '', globalRuns: new Map(), globalAbort: null,
    };
    let autoFollow = true;

    function setOpen(open) {
      panel.hidden = !open;
      toggle.classList.toggle('hidden', open);
      if (open) {
        localStorage.setItem('gullveig-chat-open', '1');
      } else {
        localStorage.removeItem('gullveig-chat-open');
      }
      if (open) {
        // Always open on the newest message, even if the panel was hidden
        // while history was bootstrapped (scrollHeight was 0 then).
        const jump = () => scrollToLatest('auto');
        requestAnimationFrame(() => { jump(); requestAnimationFrame(jump); });
        setTimeout(jump, 60);
        setTimeout(() => { jump(); if (input) input.focus(); }, 140);
        refreshChatContext();
      }
    }
    if (localStorage.getItem('gullveig-chat-open') === '1') setOpen(true);
    toggle.addEventListener('click', () => setOpen(true));
    closeBtn.addEventListener('click', () => setOpen(false));

    function api(path, opts) {
      const o = Object.assign({ credentials: 'same-origin' }, opts || {});
      o.headers = Object.assign({ 'Content-Type': 'application/json' }, opts && opts.headers ? opts.headers : {});
      return fetch('/api' + path, o);
    }

    function isReviewSource(source) {
      return source === 'scheduled_review' || source === 'watch_ready_review' || source === 'manual_review';
    }

    function sourceLabel(source) {
      if (source === 'watch_ready_review') return 'Watch-ready review';
      if (source === 'manual_review') return 'Manual review';
      return 'Scheduled review';
    }

    function triggerLabel(trigger) {
      if (trigger === 'schedule') return 'periodic schedule';
      if (trigger === 'watch_ready') return 'watch plan ready';
      if (trigger === 'manual') return 'review now';
      return trigger || '';
    }

    function modelLabelFromRun(run) {
      if (!run) return '';
      const model = run.model || run.Model || {};
      const id = model.id || model.ID || run.model_id || run.modelId || '';
      const provider = model.provider_id || model.providerId || run.provider_id || run.providerId || '';
      const variant = model.variant || model.Variant || run.variant || '';
      const name = run.model_name || run.modelName || run.ModelName || '';
      let label = name || id;
      if (!label) return '';
      if (name && id && name !== id) label = name + ' (' + id + ')';
      if (provider) label += ' · ' + provider;
      if (variant) label += ' [' + variant + ']';
      return label;
    }

    function modelLabelFromMessage(m) {
      if (!m) return '';
      return modelLabelFromRun({ model: m.model, model_name: m.model_name, run_id: m.run_id });
    }

    function modelLabelFromCatalog(models, current) {
      if (!current) return '';
      const id = current.ID || current.id || '';
      const provider = current.ProviderID || current.provider_id || '';
      const variant = current.Variant || current.variant || '';
      const match = (models || []).find((m) => (m.id === id || m.model_id === id) && (!provider || m.provider_id === provider));
      return modelLabelFromRun({ model: { id, provider_id: provider, variant }, model_name: match ? match.name : '' });
    }

    function isBusy() {
      return !!state.streaming || !!state.activeRun;
    }

    function applyBusyState() {
      const busy = isBusy();
      if (sendBtn) sendBtn.disabled = busy || !state.available;
      if (input) input.disabled = busy || !state.available;
      if (stopBtn) stopBtn.disabled = !busy || !state.available;
      if (bannerStop) {
        bannerStop.hidden = !state.activeRun;
        bannerStop.disabled = !state.activeRun;
      }
    }

    function setRunBanner(text, show) {
      if (!runBanner) return;
      runBanner.hidden = !show;
      if (runText) runText.textContent = show ? (text || '') : '';
    }

    function renderRunBanner() {
      if (state.activeRun) {
        const run = state.activeRun;
        const label = sourceLabel(run.source);
        const model = modelLabelFromRun(run);
        const parts = [label + ' in progress'];
        if (model) parts.push(model);
        if (run.session_id || run.sessionId) parts.push('session ' + (run.session_id || run.sessionId));
        setRunBanner(parts.join(' · '), true);
        if (bannerStop) {
          bannerStop.hidden = false;
          bannerStop.disabled = false;
        }
      } else if (state.streaming) {
        const parts = ['Assistant is replying…'];
        if (state.localRunModel) parts.push(state.localRunModel);
        setRunBanner(parts.join(' · '), true);
        if (bannerStop) bannerStop.hidden = true;
      } else {
        setRunBanner('', false);
      }
    }

    function setActiveRun(run) {
      state.activeRun = run || null;
      renderRunBanner();
      applyBusyState();
    }

    function updateModelBadge(text, title) {
      if (!currentModelEl) return;
      currentModelEl.textContent = text ? 'Model: ' + text : '';
      currentModelEl.title = title || 'Current session model';
    }

    async function refreshChatContext() {
      if (!contextEl) return;
      try {
        const [bRes, pRes] = await Promise.all([api('/bots'), api('/portfolio')]);
        if (!bRes.ok || !pRes.ok) return;
        const bots = ((await bRes.json()).bots || []);
        const p = await pRes.json();
        const running = bots.filter((b) => b.running).length;
        const paused = bots.filter((b) => /paused/i.test(String(b.statusText || ''))).length;
        const pnl = Number(p.totalPnL || 0);
        const parts = [running + ' bot' + (running === 1 ? '' : 's') + ' running'];
        if (paused) parts.push(paused + ' paused by protection');
        parts.push('Total PnL ' + (pnl >= 0 ? '+' : '') + pnl.toFixed(2) + ' USDT');
        contextEl.textContent = parts.join(' · ');
      } catch (_) {}
    }

    function setStatus(text, cls) {
      if (!statusEl) return;
      statusEl.textContent = text;
      statusEl.className = 'badge ' + (cls || 'info');
    }

    function isNearBottom() {
      return messagesEl.scrollHeight - messagesEl.scrollTop - messagesEl.clientHeight < 72;
    }

    function setAutoFollow(on) {
      autoFollow = !!on;
      if (latestBtn) latestBtn.hidden = autoFollow;
    }

    function scrollToLatest(behavior) {
      setAutoFollow(true);
      const top = messagesEl.scrollHeight;
      if (messagesEl.scrollTo) messagesEl.scrollTo({ top, behavior: behavior || 'auto' });
      else messagesEl.scrollTop = top;
    }

    function afterContentChange() {
      if (autoFollow) scrollToLatest('auto');
      else if (latestBtn) latestBtn.hidden = false;
    }

    messagesEl.addEventListener('scroll', () => {
      if (panel.hidden) return;
      if (isNearBottom()) setAutoFollow(true);
      else if (messagesEl.scrollHeight > messagesEl.clientHeight + 4) setAutoFollow(false);
    });
    if (latestBtn) {
      latestBtn.addEventListener('click', () => scrollToLatest('smooth'));
    }

    function formatTime(ts) {
      let d;
      if (ts == null || ts === '' || ts === 0) d = new Date();
      else {
        const n = Number(ts);
        d = Number.isFinite(n) && n > 0 ? new Date(n > 1e11 ? n : n * 1000) : new Date(ts);
      }
      if (isNaN(d.getTime())) return '';
      return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
    }

    function addCodeCopy(root) {
      root.querySelectorAll('pre').forEach((pre) => {
        if (pre.parentElement && pre.parentElement.classList.contains('code-wrap')) return;
        const wrap = document.createElement('div');
        wrap.className = 'code-wrap';
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'code-copy';
        btn.textContent = 'Copy';
        btn.addEventListener('click', async () => {
          const code = pre.innerText || '';
          try {
            if (navigator.clipboard && navigator.clipboard.writeText) await navigator.clipboard.writeText(code);
            btn.textContent = 'Copied';
          } catch (_) {
            btn.textContent = 'Failed';
          }
          setTimeout(() => { btn.textContent = 'Copy'; }, 1200);
        });
        pre.parentNode.insertBefore(wrap, pre);
        wrap.appendChild(pre);
        wrap.appendChild(btn);
      });
    }

    function renderMarkdown(el, raw) {
      const text = raw || '';
      if (!window.marked || !window.DOMPurify) {
        el.textContent = text;
        return;
      }
      try {
        const html = window.marked.parse(text, { breaks: true, gfm: true });
        el.innerHTML = window.DOMPurify.sanitize(html, { ADD_ATTR: ['target', 'rel'] });
        el.querySelectorAll('a').forEach((a) => {
          a.target = '_blank';
          a.rel = 'noopener noreferrer';
        });
      } catch (_) {
        el.textContent = text;
      }
    }

    function shortToolName(name) {
      const n = name || 'tool';
      return n.replace(/^gullveig_/, '');
    }

    function toolIcon(status) {
      if (status === 'done') return '✓';
      if (status === 'error') return '✗';
      return '…';
    }

    function toolRow(tool) {
      const row = document.createElement('div');
      const status = tool.status || 'running';
      row.className = 'chat-tool ' + status;
      if (tool.id) row.dataset.toolId = tool.id;
      row.dataset.fullName = tool.name || 'tool';
      row.title = (tool.name || 'tool') + ' · ' + status;
      const icon = document.createElement('span');
      icon.className = 'tool-icon';
      icon.textContent = toolIcon(status);
      const name = document.createElement('span');
      name.className = 'tool-name';
      name.textContent = shortToolName(tool.name);
      row.appendChild(icon);
      row.appendChild(name);
      return row;
    }

    function toolRunEl(tools) {
      const errors = tools.filter((t) => t.status === 'error').length;
      const running = tools.filter((t) => (t.status || 'running') === 'running').length;
      const done = tools.length - errors - running;
      if (tools.length < 3) {
        const box = document.createElement('div');
        box.className = 'tool-run inline-run';
        tools.forEach((t) => box.appendChild(toolRow(t)));
        return box;
      }
      const details = document.createElement('details');
      details.className = 'tool-run' + (errors ? ' has-error' : '');
      details.open = errors > 0;
      const summary = document.createElement('summary');
      const parts = [tools.length + ' tool calls', done + ' ✓'];
      if (errors) parts.push(errors + ' ✗');
      if (running) parts.push(running + ' …');
      summary.textContent = '⚙ ' + parts.join(' · ');
      details.appendChild(summary);
      const body = document.createElement('div');
      body.className = 'tool-run-body';
      tools.forEach((t) => body.appendChild(toolRow(t)));
      details.appendChild(body);
      return details;
    }

    function renderBubble(bubble) {
      if (!bubble) return;
      const host = bubble.segmentsEl;
      host.innerHTML = '';
      const segs = bubble.segments || [];
      if (!segs.length) {
        const d = document.createElement('div');
        d.className = 'chat-text muted';
        d.textContent = '…';
        host.appendChild(d);
        return;
      }
      let i = 0;
      while (i < segs.length) {
        const seg = segs[i];
        if (seg.type === 'tool') {
          const run = [];
          while (i < segs.length && segs[i].type === 'tool') {
            run.push(segs[i].tool);
            i++;
          }
          host.appendChild(toolRunEl(run));
          continue;
        }
        const div = document.createElement('div');
        div.className = 'chat-text';
        if (seg.error) div.classList.add('error');
        if (bubble.role === 'user') div.textContent = seg.text || '';
        else {
          renderMarkdown(div, seg.text || '');
          addCodeCopy(div);
        }
        host.appendChild(div);
        i++;
      }
    }

    function scheduleRender(bubble) {
      if (bubble.pending) return;
      bubble.pending = true;
      requestAnimationFrame(() => {
        bubble.pending = false;
        renderBubble(bubble);
        afterContentChange();
      });
    }

    function createBubble(role, opts) {
      const o = opts || {};
      const wrap = document.createElement('div');
      wrap.className = 'chat-msg ' + role;
      const avatar = document.createElement('div');
      avatar.className = 'chat-avatar';
      avatar.textContent = role === 'user' ? 'You' : '✦';
      const body = document.createElement('div');
      body.className = 'chat-body';
      const meta = document.createElement('div');
      meta.className = 'chat-meta';
      const author = document.createElement('span');
      author.className = 'chat-author';
      author.textContent = role === 'user' ? 'You' : 'Gullveig';
      const modelTag = document.createElement('span');
      modelTag.className = 'chat-model-tag';
      const when = document.createElement('span');
      when.className = 'chat-time';
      when.textContent = formatTime(o.time);
      meta.appendChild(author);
      meta.appendChild(modelTag);
      meta.appendChild(when);
      const copyBtn = document.createElement('button');
      copyBtn.type = 'button';
      copyBtn.className = 'chat-copy-msg';
      copyBtn.title = 'Copy message';
      copyBtn.textContent = '⧉';
      meta.appendChild(copyBtn);
      const bubbleEl = document.createElement('div');
      bubbleEl.className = 'chat-bubble';
      const segmentsEl = document.createElement('div');
      segmentsEl.className = 'chat-segments';
      bubbleEl.appendChild(segmentsEl);
      copyBtn.addEventListener('click', async () => {
        try {
          if (navigator.clipboard && navigator.clipboard.writeText) await navigator.clipboard.writeText(bubbleEl.innerText || '');
          copyBtn.textContent = '✓';
          setTimeout(() => { copyBtn.textContent = '⧉'; }, 1000);
        } catch (_) {}
      });
      body.appendChild(meta);
      body.appendChild(bubbleEl);
      wrap.appendChild(avatar);
      wrap.appendChild(body);
      messagesEl.appendChild(wrap);
      const bubble = { wrap, body, bubbleEl, segmentsEl, role, segments: [], pending: false, modelTag };
      updateBubbleModel(bubble, o.modelLabel, o.modelTitle);
      return bubble;
    }

    function updateBubbleModel(bubble, label, title) {
      if (!bubble || !bubble.modelTag) return;
      if (label) {
        bubble.modelTag.textContent = label;
        bubble.modelTag.title = title || ('Model used: ' + label);
        bubble.modelTag.hidden = false;
      } else {
        bubble.modelTag.textContent = '';
        bubble.modelTag.hidden = true;
      }
    }

    function setReviewCardStatus(card, status) {
      if (!card || !card.badge) return;
      const map = {
        running: { text: 'running', cls: 'neutral' },
        done: { text: 'done', cls: 'ok' },
        stopped: { text: 'stopped', cls: 'warn' },
        error: { text: 'error', cls: 'crit' },
        logged: { text: 'logged', cls: 'neutral' },
      };
      const info = map[status] || { text: status || 'logged', cls: 'neutral' };
      card.badge.className = 'badge ' + info.cls + ' chat-review-status';
      card.badge.textContent = info.text;
    }

    function createReviewCard(opts) {
      const o = opts || {};
      const wrap = document.createElement('div');
      wrap.className = 'chat-msg review-event';
      const avatar = document.createElement('div');
      avatar.className = 'chat-avatar review-avatar';
      avatar.textContent = '⏱';
      const body = document.createElement('div');
      body.className = 'chat-body';
      const meta = document.createElement('div');
      meta.className = 'chat-meta';
      const author = document.createElement('span');
      author.className = 'chat-author';
      author.textContent = 'Scheduled review';
      const badge = document.createElement('span');
      badge.className = 'badge neutral chat-review-status';
      badge.textContent = 'running';
      const modelTag = document.createElement('span');
      modelTag.className = 'chat-model-tag';
      const when = document.createElement('span');
      when.className = 'chat-time';
      when.textContent = formatTime(o.time);
      meta.appendChild(author);
      meta.appendChild(badge);
      meta.appendChild(modelTag);
      meta.appendChild(when);
      const bubble = document.createElement('div');
      bubble.className = 'chat-bubble review-bubble';
      const title = document.createElement('div');
      title.className = 'chat-review-title';
      title.textContent = 'Autonomous market & watch-plan review';
      const details = document.createElement('div');
      details.className = 'chat-review-details';
      bubble.appendChild(title);
      bubble.appendChild(details);
      body.appendChild(meta);
      body.appendChild(bubble);
      wrap.appendChild(avatar);
      wrap.appendChild(body);
      messagesEl.appendChild(wrap);
      return { wrap, badge, modelTag, details, bubble };
    }

    function setReviewCard(card, run) {
      if (!card || !run) return;
      const label = sourceLabel(run.source);
      if (card.wrap && card.wrap.querySelector) {
        const author = card.wrap.querySelector('.chat-author');
        if (author) author.textContent = label;
      }
      setReviewCardStatus(card, run.status || (run.id ? 'running' : 'logged'));
      const model = modelLabelFromRun(run);
      if (card.modelTag) {
        card.modelTag.textContent = model;
        card.modelTag.title = model ? ('Model used: ' + model) : '';
        card.modelTag.hidden = !model;
      }
      if (card.details) {
        const parts = [];
        if (run.trigger) parts.push('trigger: ' + triggerLabel(run.trigger));
        const session = run.session_id || run.sessionId || '';
        if (session) parts.push('session: ' + session);
        if (Array.isArray(run.plan_ids) && run.plan_ids.length) parts.push('plans: ' + run.plan_ids.join(', '));
        card.details.textContent = parts.join(' · ');
      }
    }

    function appendText(bubble, text, isError) {
      if (!text) return;
      const segs = bubble.segments;
      const last = segs[segs.length - 1];
      if (last && last.type === 'text' && !isError) {
        last.text += text;
      } else {
        const seg = { type: 'text', text };
        if (isError) seg.error = true;
        segs.push(seg);
      }
      scheduleRender(bubble);
    }

    function appendError(bubble, text) {
      const segs = bubble.segments;
      const last = segs[segs.length - 1];
      if (last && last.type === 'text' && last.error) {
        last.text += '\n' + text;
      } else {
        segs.push({ type: 'text', text, error: true });
      }
      scheduleRender(bubble);
    }

    function findTool(bubble, id) {
      for (const s of bubble.segments) {
        if (s.type === 'tool' && s.tool && s.tool.id === id) return s.tool;
      }
      return null;
    }

    function upsertTool(bubble, tool) {
      if (!tool || !tool.id) return;
      const status = tool.status || 'running';
      let existing = findTool(bubble, tool.id);
      if (existing) {
        if (tool.name) existing.name = tool.name;
        existing.status = status;
      } else {
        existing = { id: tool.id, name: tool.name || 'tool', status };
        bubble.segments.push({ type: 'tool', tool: existing });
      }
      scheduleRender(bubble);
    }

    function addMessage(role, text) {
      const bubble = createBubble(role);
      if (text) bubble.segments.push({ type: 'text', text });
      renderBubble(bubble);
      afterContentChange();
      return bubble;
    }

    function messageSegments(m) {
      const segs = [];
      if (m.role === 'user') {
        segs.push({ type: 'text', text: m.text || '' });
        return segs;
      }
      if (Array.isArray(m.parts) && m.parts.length) {
        m.parts.forEach((p) => {
          if (p.type === 'tool' && p.tool) {
            upsertSegment(segs, p.tool);
          } else if (p.text) {
            const last = segs[segs.length - 1];
            if (last && last.type === 'text') last.text += p.text;
            else segs.push({ type: 'text', text: p.text });
          }
        });
        return segs;
      }
      if (m.text) segs.push({ type: 'text', text: m.text });
      (m.tools || []).forEach((t) => upsertSegment(segs, t));
      return segs;
    }

    function upsertSegment(segs, tool) {
      if (!tool || !tool.id) return;
      const status = tool.status || 'running';
      let existing = null;
      for (const s of segs) {
        if (s.type === 'tool' && s.tool && s.tool.id === tool.id) {
          existing = s.tool;
          break;
        }
      }
      if (existing) {
        if (tool.name) existing.name = tool.name;
        existing.status = status;
      } else {
        segs.push({ type: 'tool', tool: { id: tool.id, name: tool.name || 'tool', status } });
      }
    }

    function addPermission(perm) {
      const box = document.createElement('div');
      box.className = 'chat-permission';
      const label = document.createElement('div');
      label.className = 'chat-permission-title';
      label.textContent = 'Permission requested: ' + (perm.action || '');
      box.appendChild(label);
      if (perm.message) {
        const msg = document.createElement('div');
        msg.className = 'chat-permission-msg';
        msg.textContent = perm.message;
        box.appendChild(msg);
      }
      if (Array.isArray(perm.resources) && perm.resources.length) {
        const res = document.createElement('div');
        res.className = 'chat-permission-resources muted';
        res.textContent = perm.resources.join(', ');
        box.appendChild(res);
      }
      const actions = document.createElement('div');
      actions.className = 'chat-permission-actions';
      [['once', 'Allow once'], ['always', 'Allow always'], ['reject', 'Reject']].forEach(([dec, title]) => {
        const b = document.createElement('button');
        b.type = 'button';
        b.textContent = title;
        if (dec === 'reject') b.className = 'danger';
        b.onclick = async () => {
          await api('/chat/permissions/' + encodeURIComponent(perm.id), {
            method: 'POST', body: JSON.stringify({ decision: dec }),
          });
          box.remove();
        };
        actions.appendChild(b);
      });
      box.appendChild(actions);
      permEl.appendChild(box);
    }

    function renderModel(options, current) {
      state.models = options || [];
      state.selectedModel = current || null;
      modelSel.innerHTML = '';
      state.models.forEach((m) => {
        const o = document.createElement('option');
        o.value = JSON.stringify({ id: m.id, provider_id: m.provider_id, variant: m.variant || '' });
        o.textContent = (m.name || m.id) + (m.variant ? ' (' + m.variant + ')' : '');
        if (current && (current.ID || current.id) === m.id && (current.ProviderID || current.provider_id) === m.provider_id) {
          o.selected = true;
        }
        modelSel.appendChild(o);
      });
      modelSel.style.display = state.models.length > 1 ? '' : 'none';
      updateModelBadge(modelLabelFromCatalog(state.models, current), 'Current session model');
    }

    function renderBootstrap(data) {
      const st = data.status || {};
      state.available = !!st.available;
      state.globalRuns.clear();
      modelSel.innerHTML = '';
      if (!state.available) {
        setStatus('unavailable', 'crit');
        const msg = st.reason || 'Chat backend is unavailable';
        if (messagesEl.children.length === 0) {
          const b = createBubble('assistant');
          appendError(b, msg);
          renderBubble(b);
        }
        setActiveRun(null);
        applyBusyState();
        return;
      }
      setStatus('ready', 'ok');
      renderModel(data.models, data.model || (data.session && data.session.model));
      if (data.session) {
        panel.title = 'workspace: ' + (st.workspace || '') + ' · session: ' + data.session.id;
      }
      (data.messages || []).forEach((m) => {
        if (isReviewSource(m.source)) {
          const card = createReviewCard({ time: m.created_at });
          setReviewCard(card, {
            source: m.source, trigger: m.trigger, status: m.status || 'done',
            model: m.model, model_name: m.model_name, session_id: m.session_id, id: m.run_id,
          });
          return;
        }
        const bubble = createBubble(m.role || 'assistant', {
          time: m.created_at, modelLabel: modelLabelFromMessage(m),
        });
        bubble.segments = messageSegments(m);
        renderBubble(bubble);
      });
      if (!(data.messages || []).length) {
        addMessage('assistant', 'Ready to help. Ask what to do with bots or the market.');
      }
      if (st.active_run && st.active_run.source !== 'user') {
        handleGlobalRunStart(st.active_run);
      } else {
        setActiveRun(null);
      }
      applyBusyState();
      setAutoFollow(true);
      const jump = () => scrollToLatest('auto');
      requestAnimationFrame(() => { jump(); requestAnimationFrame(jump); });
      setTimeout(jump, 80);
    }

    async function bootstrapChat() {
      if (messagesEl) messagesEl.innerHTML = '';
      setStatus('connecting…', 'info');
      try {
        const res = await api('/chat/bootstrap');
        const data = await res.json();
        if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
        renderBootstrap(data);
      } catch (e) {
        setStatus('unavailable', 'crit');
        sendBtn.disabled = true;
        input.disabled = true;
        if (messagesEl.children.length === 0) {
          const b = createBubble('assistant');
          appendError(b, e.message || 'Chat backend unavailable');
          renderBubble(b);
        }
      }
    }

    function setStreaming(on) {
      state.streaming = on;
      renderRunBanner();
      applyBusyState();
    }

    function handleSSEBlock(block, bubble) {
      const lines = block.split('\n');
      let evName = 'message';
      const dataLines = [];
      lines.forEach((line) => {
        if (line.startsWith('event:')) evName = line.slice(6).trim();
        else if (line.startsWith('data:')) dataLines.push(line.slice(5).trim());
      });
      if (!dataLines.length) return false;
      let payload;
      try { payload = JSON.parse(dataLines.join('\n')); } catch (_) { return false; }
      const type = payload.type || evName;
      if (type === 'run_started' || type === 'run_state') {
        const run = payload.run;
        if (run) {
          state.localRunId = run.id || '';
          state.localRunModel = modelLabelFromRun(run);
          if (bubble) {
            bubble.runId = run.id || '';
            bubble.runSource = run.source || 'user';
            updateBubbleModel(bubble, state.localRunModel, 'Model used for this reply');
          }
          renderRunBanner();
          applyBusyState();
        }
      } else if (type === 'delta') {
        appendText(bubble, payload.text || '');
      } else if (type === 'tool') {
        upsertTool(bubble, payload.tool);
      } else if (type === 'permission') {
        addPermission(payload.permission || payload);
      } else if (type === 'stopped') {
        if (bubble) bubble.stopped = true;
      } else if (type === 'error') {
        appendError(bubble, '⚠ ' + (payload.error || 'error'));
      } else if (type === 'run_finished') {
        const run = payload.run;
        if (run && bubble) {
          const label = modelLabelFromRun(run);
          if (label) updateBubbleModel(bubble, label, 'Model used for this reply');
          if (run.status === 'stopped' && !bubble.stoppedNote) {
            bubble.stoppedNote = true;
            const has = (bubble.segments || []).length > 0;
            appendText(bubble, (has ? '\n\n' : '') + '_Stopped by user._');
          }
          bubble.runStatus = run.status || '';
          scheduleRender(bubble);
        }
        if (state.localRunId && (!run || !run.id || state.localRunId === run.id)) {
          state.localRunId = '';
          state.localRunModel = '';
          renderRunBanner();
          applyBusyState();
        }
      } else if (type === 'done') {
        renderBubble(bubble);
        return true;
      }
      return false;
    }

    async function sendPrompt(text) {
      if (isBusy() || !text.trim()) return;
      setAutoFollow(true);
      addMessage('user', text);
      const bubble = createBubble('assistant');
      renderBubble(bubble);
      afterContentChange();
      state.localRunId = '';
      state.localRunModel = '';
      setStreaming(true);
      try {
        const res = await api('/chat/messages', { method: 'POST', body: JSON.stringify({ text }) });
        if (!res.ok) {
          let msg = 'HTTP ' + res.status;
          try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
          appendError(bubble, msg);
          return;
        }
        const reader = res.body.getReader();
        const decoder = new TextDecoder();
        let buf = '';
        while (true) {
          const { value, done } = await reader.read();
          if (done) break;
          buf += decoder.decode(value, { stream: true });
          let idx;
          while ((idx = buf.indexOf('\n\n')) >= 0) {
            const block = buf.slice(0, idx);
            buf = buf.slice(idx + 2);
            handleSSEBlock(block, bubble);
          }
        }
      } catch (e) {
        appendError(bubble, '⚠ ' + (e.message || e));
      } finally {
        renderBubble(bubble);
        state.localRunId = '';
        state.localRunModel = '';
        setStreaming(false);
        refreshChatContext();
        input.focus();
      }
    }

    function autoResizeInput() {
      if (!input) return;
      input.style.height = 'auto';
      input.style.height = Math.min(input.scrollHeight || 24, 140) + 'px';
    }
    input.addEventListener('input', autoResizeInput);

    form.addEventListener('submit', (e) => {
      e.preventDefault();
      if (isBusy()) return;
      const text = input.value.trim();
      if (!text) return;
      input.value = '';
      autoResizeInput();
      sendPrompt(text);
    });
    input.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        form.requestSubmit();
      }
    });
    async function stopActiveAnalysis() {
      if (stopBtn) stopBtn.disabled = true;
      if (bannerStop) bannerStop.disabled = true;
      try {
        await api('/chat/stop', { method: 'POST', body: '{}' });
      } catch (_) {}
      setTimeout(async () => {
        try {
          const res = await api('/chat/status');
          if (!res.ok) return;
          const st = await res.json();
          if (!st.active_run && !state.streaming) {
            setActiveRun(null);
            applyBusyState();
          }
        } catch (_) {}
      }, 1500);
    }
    if (stopBtn) stopBtn.addEventListener('click', stopActiveAnalysis);
    if (bannerStop) bannerStop.addEventListener('click', stopActiveAnalysis);
    if (quickEl) {
      quickEl.addEventListener('click', (e) => {
        const b = e.target instanceof Element ? e.target.closest('button[data-prompt]') : null;
        if (!b || isBusy()) return;
        sendPrompt(b.dataset.prompt || b.textContent || '');
      });
    }
    if (exportBtn) {
      exportBtn.addEventListener('click', () => {
        const lines = [];
        messagesEl.querySelectorAll('.chat-msg').forEach((el) => {
          const role = el.classList.contains('user') ? 'You' : (el.classList.contains('review-event') ? 'Scheduled review' : 'Assistant');
          const body = el.querySelector('.chat-bubble');
          if (body) lines.push(role + ':\n' + (body.innerText || '').trim());
        });
        const blob = new Blob([lines.join('\n\n---\n\n') + '\n'], { type: 'text/markdown;charset=utf-8' });
        const a = document.createElement('a');
        const d = new Date();
        const pad = (n) => String(n).padStart(2, '0');
        a.href = URL.createObjectURL(blob);
        a.download = 'gullveig-chat-' + d.getFullYear() + pad(d.getMonth() + 1) + pad(d.getDate()) + '-' + pad(d.getHours()) + pad(d.getMinutes()) + '.md';
        document.body.appendChild(a);
        a.click();
        setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 100);
      });
    }
    if (resetBtn) {
      resetBtn.addEventListener('click', async () => {
        if (isBusy()) return;
        if (!window.confirm('Start a new chat? The panel will clear; previous messages stay in the old session history.')) return;
        resetBtn.disabled = true;
        try {
          const res = await api('/chat/reset', { method: 'POST', body: '{}' });
          if (!res.ok) {
            let msg = 'Could not start a new chat';
            try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
            addMessage('assistant', '⚠ ' + msg);
            return;
          }
          setAutoFollow(true);
          await bootstrapChat();
          refreshChatContext();
        } finally {
          resetBtn.disabled = false;
        }
      });
    }
    if (modelSel) {
      modelSel.addEventListener('change', async () => {
        try {
          const ref = JSON.parse(modelSel.value);
          const res = await api('/chat/model', { method: 'POST', body: JSON.stringify(ref) });
          if (res.ok) {
            state.selectedModel = ref;
            updateModelBadge(modelLabelFromCatalog(state.models, ref), 'Current session model');
          }
        } catch (_) {}
      });
    }

    function parseSSEPayload(block) {
      let evName = 'message';
      const dataLines = [];
      String(block || '').split('\n').forEach((line) => {
        if (line.startsWith('event:')) evName = line.slice(6).trim();
        else if (line.startsWith('data:')) dataLines.push(line.slice(5).trim());
      });
      if (!dataLines.length) return null;
      try {
        const payload = JSON.parse(dataLines.join('\n'));
        return { type: payload.type || evName, payload };
      } catch (_) {
        return null;
      }
    }

    function handleGlobalRunStart(run) {
      if (!run || !run.id || run.source === 'user') return;
      let entry = state.globalRuns.get(run.id);
      if (!entry) {
        const card = createReviewCard({ time: run.started_at });
        const bubble = createBubble('assistant', { modelLabel: modelLabelFromRun(run) });
        bubble.runId = run.id;
        bubble.runSource = run.source;
        renderBubble(bubble);
        entry = { run, card, bubble };
        state.globalRuns.set(run.id, entry);
        afterContentChange();
      } else {
        entry.run = Object.assign({}, entry.run, run);
      }
      setReviewCard(entry.card, entry.run);
      updateBubbleModel(entry.bubble, modelLabelFromRun(entry.run));
      if (entry.run.status === 'running' || !run.status) {
        setActiveRun(entry.run);
      }
    }

    function handleGlobalRunEvent(type, payload) {
      if (!payload) return;
      const run = payload.run || null;
      if (type === 'run_started' || type === 'run_state') {
        if (run) handleGlobalRunStart(run);
        return;
      }
      if (type === 'run_finished') {
        if (!run) return;
        let entry = state.globalRuns.get(run.id);
        if (!entry && isReviewSource(run.source)) {
          handleGlobalRunStart(run);
          entry = state.globalRuns.get(run.id);
        }
        if (!entry) return;
        entry.run = Object.assign({}, entry.run, run);
        setReviewCard(entry.card, entry.run);
        updateBubbleModel(entry.bubble, modelLabelFromRun(entry.run));
        if (run.status === 'stopped') {
          const has = (entry.bubble.segments || []).length > 0;
          appendText(entry.bubble, (has ? '\n\n' : '') + '_Stopped by user._');
        } else if (run.status === 'error' && run.error && !(entry.bubble.segments || []).length) {
          appendError(entry.bubble, '⚠ ' + run.error);
        }
        renderBubble(entry.bubble);
        if (state.activeRun && state.activeRun.id === run.id) setActiveRun(null);
        afterContentChange();
        state.globalRuns.delete(run.id);
        refreshChatContext();
        return;
      }
      const runId = payload.run_id || payload.runId || (run && run.id) || '';
      const entry = runId ? state.globalRuns.get(runId) : null;
      if (!entry) return;
      if (type === 'delta') {
        appendText(entry.bubble, payload.text || '');
      } else if (type === 'tool') {
        upsertTool(entry.bubble, payload.tool);
      } else if (type === 'permission') {
        addPermission(payload.permission || payload);
      } else if (type === 'error') {
        appendError(entry.bubble, '⚠ ' + (payload.error || 'error'));
      }
    }

    async function connectChatEvents() {
      if (state.globalAbort) {
        try { state.globalAbort.abort(); } catch (_) {}
      }
      const ac = new AbortController();
      state.globalAbort = ac;
      try {
        const res = await fetch('/api/chat/events', { credentials: 'same-origin', signal: ac.signal });
        if (!res.ok || !res.body) throw new Error('HTTP ' + res.status);
        const reader = res.body.getReader();
        const decoder = new TextDecoder();
        let buf = '';
        while (true) {
          const { value, done } = await reader.read();
          if (done) break;
          buf += decoder.decode(value, { stream: true });
          let idx;
          while ((idx = buf.indexOf('\n\n')) >= 0) {
            const block = buf.slice(0, idx);
            buf = buf.slice(idx + 2);
            const parsed = parseSSEPayload(block);
            if (parsed) handleGlobalRunEvent(parsed.type, parsed.payload);
          }
        }
      } catch (_) {}
      if (!ac.signal.aborted) {
        setTimeout(() => { if (state.globalAbort === ac) connectChatEvents(); }, 2000);
      }
    }

    bootstrapChat();
    connectChatEvents();
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
