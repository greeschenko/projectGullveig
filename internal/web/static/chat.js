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

    let state = { available: false, streaming: false, models: [] };

    function setOpen(open) {
      panel.hidden = !open;
      toggle.classList.toggle('hidden', open);
      if (open) localStorage.setItem('gullveig-chat-open', '1');
      else localStorage.removeItem('gullveig-chat-open');
      if (open) setTimeout(() => input && input.focus(), 50);
    }
    if (localStorage.getItem('gullveig-chat-open') === '1') setOpen(true);
    toggle.addEventListener('click', () => setOpen(true));
    closeBtn.addEventListener('click', () => setOpen(false));

    function api(path, opts) {
      const o = Object.assign({ credentials: 'same-origin' }, opts || {});
      o.headers = Object.assign({ 'Content-Type': 'application/json' }, opts && opts.headers ? opts.headers : {});
      return fetch('/api' + path, o);
    }

    function setStatus(text, cls) {
      if (!statusEl) return;
      statusEl.textContent = text;
      statusEl.className = 'badge ' + (cls || 'info');
    }

    function scrollBottom() {
      messagesEl.scrollTop = messagesEl.scrollHeight;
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

    function renderBubble(bubble) {
      if (!bubble) return;
      if (bubble.role === 'user') bubble.body.textContent = bubble.raw || '';
      else renderMarkdown(bubble.body, bubble.raw || '');
    }

    function addMessage(role, text) {
      const wrap = document.createElement('div');
      wrap.className = 'chat-msg ' + role;
      const meta = document.createElement('div');
      meta.className = 'chat-meta';
      meta.textContent = role === 'user' ? 'You' : 'Assistant';
      const body = document.createElement('div');
      body.className = 'chat-text';
      const tools = document.createElement('div');
      tools.className = 'chat-tools';
      wrap.appendChild(meta);
      wrap.appendChild(body);
      wrap.appendChild(tools);
      const bubble = { wrap, body, tools, role, raw: text || '', pending: false, error: false };
      renderBubble(bubble);
      messagesEl.appendChild(wrap);
      scrollBottom();
      return bubble;
    }

    function scheduleRender(bubble) {
      if (bubble.pending) return;
      bubble.pending = true;
      requestAnimationFrame(() => {
        bubble.pending = false;
        renderBubble(bubble);
        scrollBottom();
      });
    }

    function addTool(bubble, tool) {
      if (!bubble || !tool || !tool.id) return;
      let chip = bubble.tools.querySelector('[data-tool-id="' + CSS.escape(tool.id) + '"]');
      if (!chip) {
        chip = document.createElement('span');
        chip.className = 'chat-tool';
        chip.dataset.toolId = tool.id;
        bubble.tools.appendChild(chip);
      }
      const status = tool.status || 'running';
      chip.className = 'chat-tool ' + status;
      const name = tool.name || chip.dataset.name || 'tool';
      chip.dataset.name = name;
      chip.textContent = name + ' · ' + status;
    }

    function addPermission(perm) {
      const box = document.createElement('div');
      box.className = 'chat-permission';
      const label = document.createElement('div');
      label.textContent = 'Permission: ' + (perm.action || '') + ' ' + (perm.message || '');
      box.appendChild(label);
      ['once', 'always', 'reject'].forEach((dec) => {
        const b = document.createElement('button');
        b.type = 'button';
        b.textContent = dec;
        if (dec === 'reject') b.className = 'danger';
        b.onclick = async () => {
          await api('/chat/permissions/' + encodeURIComponent(perm.id), {
            method: 'POST', body: JSON.stringify({ decision: dec }),
          });
          box.remove();
        };
        box.appendChild(b);
      });
      permEl.appendChild(box);
    }

    function renderModel(options, current) {
      modelSel.innerHTML = '';
      (options || []).forEach((m) => {
        const o = document.createElement('option');
        o.value = JSON.stringify({ id: m.id, provider_id: m.provider_id, variant: m.variant || '' });
        o.textContent = (m.name || m.id) + (m.variant ? ' (' + m.variant + ')' : '');
        if (current && (current.ID || current.id) === m.id && (current.ProviderID || current.provider_id) === m.provider_id) {
          o.selected = true;
        }
        modelSel.appendChild(o);
      });
      modelSel.style.display = (options || []).length > 1 ? '' : 'none';
    }

    function renderBootstrap(data) {
      const st = data.status || {};
      state.available = !!st.available;
      modelSel.innerHTML = '';
      if (!state.available) {
        setStatus('unavailable', 'crit');
        const msg = st.reason || 'Chat backend is unavailable';
        if (messagesEl.children.length === 0) {
          const b = addMessage('assistant', msg);
          b.body.className = 'chat-text error';
        }
        sendBtn.disabled = true;
        stopBtn.disabled = true;
        input.disabled = true;
        return;
      }
      setStatus('ready', 'ok');
      input.disabled = false;
      sendBtn.disabled = false;
      stopBtn.disabled = true;
      renderModel(data.models, data.model || (data.session && data.session.model));
      if (data.session) {
        panel.title = 'workspace: ' + (st.workspace || '') + ' · session: ' + data.session.id;
      }
      (data.messages || []).forEach((m) => {
        const b = addMessage(m.role, m.text || '');
        (m.tools || []).forEach(t => addTool(b, t));
      });
      if (!(data.messages || []).length) {
        addMessage('assistant', 'Готовий допомогти. Напишіть, що зробити з ботами або ринком.');
      }
    }

    async function bootstrapChat() {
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
          const b = addMessage('assistant', e.message || 'Chat backend unavailable');
          b.body.className = 'chat-text error';
        }
      }
    }

    function setStreaming(on) {
      state.streaming = on;
      sendBtn.disabled = on || !state.available;
      stopBtn.disabled = !on;
      input.disabled = on || !state.available;
    }

    function handleSSEBlock(block, bubble) {
      const lines = block.split('\n');
      let evName = 'message';
      let dataLines = [];
      lines.forEach((line) => {
        if (line.startsWith('event:')) evName = line.slice(6).trim();
        else if (line.startsWith('data:')) dataLines.push(line.slice(5).trim());
      });
      if (!dataLines.length) return false;
      let payload;
      try { payload = JSON.parse(dataLines.join('\n')); } catch (_) { return false; }
      const type = payload.type || evName;
      if (type === 'delta') {
        bubble.raw += payload.text || '';
        scheduleRender(bubble);
      } else if (type === 'tool') {
        addTool(bubble, payload.tool);
      } else if (type === 'permission') {
        addPermission(payload.permission || payload);
      } else if (type === 'error') {
        bubble.error = true;
        bubble.body.classList.add('error');
        bubble.raw += (bubble.raw ? '\n\n' : '') + '⚠ ' + (payload.error || 'error');
        renderBubble(bubble);
        scrollBottom();
      } else if (type === 'done') {
        renderBubble(bubble);
        return true;
      }
      return false;
    }

    async function sendPrompt(text) {
      if (state.streaming || !text.trim()) return;
      addMessage('user', text);
      const bubble = addMessage('assistant', '');
      setStreaming(true);
      try {
        const res = await api('/chat/messages', { method: 'POST', body: JSON.stringify({ text }) });
        if (!res.ok) {
          let msg = 'HTTP ' + res.status;
          try { const d = await res.json(); if (d.error) msg = d.error; } catch (_) {}
          bubble.error = true;
          bubble.body.classList.add('error');
          bubble.raw = msg;
          renderBubble(bubble);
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
        bubble.error = true;
        bubble.body.classList.add('error');
        bubble.raw += (bubble.raw ? '\n\n' : '') + '⚠ ' + (e.message || e);
        renderBubble(bubble);
      } finally {
        renderBubble(bubble);
        setStreaming(false);
        input.focus();
      }
    }

    form.addEventListener('submit', (e) => {
      e.preventDefault();
      const text = input.value.trim();
      if (!text) return;
      input.value = '';
      sendPrompt(text);
    });
    input.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        form.requestSubmit();
      }
    });
    stopBtn.addEventListener('click', async () => {
      try { await api('/chat/stop', { method: 'POST', body: '{}' }); } catch (_) {}
    });
    if (modelSel) {
      modelSel.addEventListener('change', async () => {
        try {
          const ref = JSON.parse(modelSel.value);
          await api('/chat/model', { method: 'POST', body: JSON.stringify(ref) });
        } catch (_) {}
      });
    }

    bootstrapChat();
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
