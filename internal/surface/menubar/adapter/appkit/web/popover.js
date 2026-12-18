// The popover's page: it draws whatever page Go hands cappy.render, and posts
// a control's action id back, with its words, through the web view's "cappy"
// message handler. It holds no rules: what a press does, and whether it may,
// is Go's (internal/surface/menubar/app). A control with a confirmation asks
// it here, inline, before it posts.
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);
  const icons = window.CAPPY_ICONS || {};
  const glyphs = window.CAPPY_GLYPHS || {};
  const g = (name) => glyphs[name] || '';
  const handlers = (window.webkit && window.webkit.messageHandlers) || {};
  const handler = handlers.cappy;
  const post = (msg) => (handler ? handler.postMessage(JSON.stringify(msg)) : console.log('cappy', msg));

  let page = null;
  let mode = 'task';
  const drafts = {};

  // act posts id with words, asking c first where the control carries one.
  function act(id, words, c) {
    if (!id) return Promise.resolve(false);
    return (c ? ask(c) : Promise.resolve(true)).then((ok) => {
      if (ok) post({ action: id, words: words || '' });
      return ok;
    });
  }

  function ask(c) {
    $('confirm-q').textContent = c.question;
    $('confirm-d').textContent = c.detail || '';
    $('confirm-yes').textContent = c.answer || 'OK';
    $('confirm').hidden = false;
    $('confirm-yes').focus();
    return new Promise((resolve) => {
      const done = (ok) => {
        $('confirm').hidden = true;
        $('confirm-yes').onclick = $('confirm-no').onclick = null;
        resolve(ok);
      };
      $('confirm-yes').onclick = () => done(true);
      $('confirm-no').onclick = () => done(false);
    });
  }

  function flash(text) {
    let f = document.querySelector('.flash');
    if (!f) {
      f = document.createElement('div');
      f.className = 'flash';
      $('home').appendChild(f);
    }
    f.textContent = text;
    f.style.opacity = 1;
    clearTimeout(f.t);
    f.t = setTimeout(() => (f.style.opacity = 0), 1600);
  }

  // A control is drawn with data-act (and data-words, data-confirm) and
  // pressed through one listener, so a redraw needs no rebinding.
  const attrs = (id, words, c) => (id ? ` data-act="${esc(id)}"` + (words ? ` data-words="${esc(words)}"` : '') + (c ? ` data-confirm="${esc(JSON.stringify(c))}"` : '') : ' disabled');
  document.addEventListener('click', (e) => {
    const el = e.target.closest('[data-act]');
    if (!el || el.disabled) return;
    e.preventDefault();
    const c = el.dataset.confirm ? JSON.parse(el.dataset.confirm) : null;
    act(el.dataset.act, el.dataset.words, c);
  });

  function spark(values) {
    if (!values || values.length < 2) return '';
    const top = Math.max(1.2, ...values) * 1.1;
    const x = (i) => (i / (values.length - 1)) * 100;
    const y = (v) => 34 - (v / top) * 32;
    const pts = values.map((v, i) => `${x(i).toFixed(2)},${y(v).toFixed(2)}`);
    return `<svg class="spark" viewBox="0 0 100 34" preserveAspectRatio="none" aria-hidden="true">` +
      `<path class="area" d="M0,34 L${pts.join(' L')} L100,34 Z"/><line class="pace" x1="0" x2="100" y1="${y(1).toFixed(2)}" y2="${y(1).toFixed(2)}"/>` +
      `<path class="line" d="M${pts.join(' L')}"/></svg>`;
  }

  function meter(m) {
    if (!m.known) return `<span class="m unknown" title="${esc(m.label)} unknown"></span>`;
    const left = Math.max(0, Math.min(1, m.remaining));
    const cls = left <= 0.05 ? 'out' : left < 0.25 ? 'low' : '';
    return `<span class="m ${cls}" title="${esc(m.label)} ${Math.round(left * 100)}% left"><i style="width:${(left * 100).toFixed(1)}%"></i></span>`;
  }

  function seats(list) {
    if (!list || !list.length) return '';
    return '<div class="seats">' + list.map((s) => {
      const tip = s.name + (s.mine ? ' (you)' : '') + (s.note ? ' · ' + s.note : '') + (s.meters || []).map((m) => ` · ${m.label} ${m.known ? Math.round(m.remaining * 100) + '%' : '?'}`).join('');
      if (!s.meters) return `<div class="seat unmeasured" title="${esc(tip)}"><span class="m"></span><span class="m"></span></div>`;
      return `<div class="seat" title="${esc(tip)}">${s.meters.map(meter).join('')}</div>`;
    }).join('') + '</div>';
  }

  function cards(list) {
    $('cards').innerHTML = list.map((c) => {
      const tag = c.action ? 'button' : 'div';
      return `<${tag} class="card ${esc(c.tone)}${c.action ? ' press' : ''}"${c.action ? attrs(c.action) : ''} title="${esc(c.tip || '')}">` +
        `<span class="label">${esc(c.name)}</span><span class="value">${esc(c.value)}</span><span class="note">${esc(c.note || '')}</span>` +
        seats(c.seats) + spark(c.spark) + `</${tag}>`;
    }).join('');
  }

  function questions(q) {
    if (q.unread) return `<div class="box"><div class="head">Questions</div><div class="muted">${esc(q.unread)}</div></div>`;
    if (!q.open.length) return '';
    return `<div class="box"><div class="head"><span class="grow">Needs you</span><span class="aside">${q.open.length} open</span></div>` + q.open.map((o) => {
      const chips = (o.judged ? '<span class="chip judged">cappy\'s reading</span>' : '');
      return `<div class="q" data-q="${esc(o.id)}"><div class="sub">${esc(o.meta)}</div><div class="text">${esc(o.text)}</div>` +
        (o.command ? `<div class="sub">Run <code>${esc(o.command)}</code></div>` : '') +
        (chips ? `<div class="chips">${chips}</div>` : '') +
        ((o.options || []).length ? `<div class="chips">${o.options.map((b) => `<button class="btn"${attrs(b.action, b.words, b.confirm)}>${esc(b.label)}</button>`).join('')}</div>` : '') +
        (o.answer ? `<textarea rows="1" data-draft="${esc(o.id)}" placeholder="${esc(o.lands)}"></textarea>` : '') +
        `<div class="actions">${o.open ? `<button class="link"${attrs(o.open)}>Open session</button>` : ''}<span class="grow"></span>` +
        (o.dismiss ? `<button class="btn"${attrs(o.dismiss.action, '', o.dismiss.confirm)}>Dismiss</button>` : '') +
        (o.answer ? `<button class="btn primary" data-answer="${esc(o.id)}">Answer</button>` : '') +
        `</div></div>`;
    }).join('') + '</div>';
  }

  const laneDot = (state) => esc(String(state || '').split(/\s/)[0]);
  function loop(l) {
    if (!l.shown) return '';
    const pace = (l.pace || []).map((b) => `<button class="btn${b.on ? ' on' : ''}" title="${esc(b.note || '')}"${attrs(b.action, '', b.confirm)}>${g(b.icon)}${esc(b.label)}</button>`).join('');
    const lanes = l.lanesUnread ? `<div class="muted">${esc(l.lanesUnread)}</div>` : l.lanes.map((x) =>
      `<button class="item${x.action ? ' press' : ''}"${attrs(x.action)}><span class="dot ${laneDot(x.state)}"></span><span class="t">${esc(x.title)}</span><span class="r">${esc([x.state, x.age].filter(Boolean).join(' · '))}</span></button>`).join('');
    return `<div class="box"><div class="head"><span class="grow">Loop</span>${pace ? `<span class="pace">${pace}</span>` : ''}${l.paceUnread ? `<span class="aside">${esc(l.paceUnread)}</span>` : ''}</div>` +
      `<div>${esc(l.title)}</div>${l.detail ? `<div class="sub">${esc(l.detail)}</div>` : ''}` +
      (l.summary ? `<div class="summary" title="${esc(l.summary)}">${esc(l.summary)} <span class="muted">${esc(l.summaryNote || '')}</span></div>` : '') +
      `<div class="list">${lanes}</div></div>`;
  }

  function tasks(t) {
    if (!t.shown) return '';
    const rows = t.open.map((o) => `<button class="item${o.action ? ' press' : ''}"${attrs(o.action)} title="${esc(o.why || o.words || '')}"><span class="dot${o.running ? ' running' : ''}"></span><span class="t">${esc(o.title)}</span><span class="r">${o.running ? 'running' : ''}</span></button>`).join('');
    return `<div class="box"><div class="head"><span class="grow">Tasks</span><span class="aside">${esc(t.counts)}</span></div>` +
      (t.unread ? `<div class="muted">${esc(t.unread)}</div>` : '') + (rows ? `<div class="tasks-frame list">${rows}</div>` : '') + '</div>';
  }

  function meetings(m) {
    if (!m.shown) return '';
    const rows = m.unread ? `<div class="muted">${esc(m.unread)}</div>` : m.today.length ? m.today.map((x) =>
      `<button class="item when${x.action ? ' press' : ''}"${attrs(x.action)}><span class="w">${esc(x.when)}</span><span class="t">${esc(x.title)}<small>${esc(x.meta)}</small></span><span class="r">${x.transcript ? `<span class="link" data-act="${esc(x.transcript)}">transcript</span>` : ''}</span></button>`).join('') : '<div class="muted">No meetings today</div>';
    return `<div class="box"><div class="head"><span class="grow">Today</span></div><div class="list">${rows}</div>` +
      `<button class="link"${attrs(m.week.action)}>${esc(m.week.label)} →</button></div>`;
  }

  function modes(list) {
    if (!list.length) {
      $('capture').hidden = true;
      return;
    }
    $('capture').hidden = false;
    if (!list.some((m) => m.id === mode)) mode = list[0].id;
    $('modes').innerHTML = list.map((m) => `<button type="button" role="radio" data-mode="${esc(m.id)}" aria-checked="${m.id === mode}" title="${esc(m.key || '')}">${esc(m.label)}</button>`).join('');
    const cur = list.find((m) => m.id === mode);
    $('words').placeholder = cur.placeholder;
  }

  // art is an icon's drawing: an embedded image, else a glyph, else none.
  const art = (name) => (name && icons[name] ? `<img src="${icons[name]}" alt="">` : g(name));

  function tile(t) {
    return `<button class="tile ${esc(t.state)}${t.action ? ' press' : ''}" title="${esc(t.tip)}"${t.action ? attrs(t.action) : ''}>${art(t.icon) || esc(t.name.slice(0, 1).toUpperCase())}</button>`;
  }

  function comp(c) {
    return `<button class="comp ${esc(c.state)}${c.action ? ' press' : ''}" title="${esc(c.tip)}"${c.action ? attrs(c.action) : ''}>${art(c.icon)}<span class="cl">${esc(c.label)}</span><span class="cv">${esc(c.version)}</span></button>`;
  }

  function settings(s) {
    const pair = [
      s.upgrade ? `<button class="btn"${attrs(s.upgrade.action, '', s.upgrade.confirm)}>${g(s.upgrade.icon)}${esc(s.upgrade.label)}</button>` : '',
      s.quit ? `<button class="btn"${attrs(s.quit)}>${g('logout')}Quit</button>` : '',
    ].join('');
    $('settings-body').innerHTML =
      `<div class="box"><div class="head"><span class="grow">Capture on this Mac</span>` +
      (s.editConfig ? `<button class="link aside"${attrs(s.editConfig)}>Edit config.toml</button>` : '') + '</div>' +
      (s.sourcesUnread ? `<div class="muted">${esc(s.sourcesUnread)}</div>` : `<div class="tiles">${s.sources.map(tile).join('')}</div>`) + '</div>' +
      `<div class="comps">${s.components.map(comp).join('')}</div>` +
      (s.updateFailed ? `<div class="sub" title="${esc(s.updateFailed)}">Last upgrade failed: ${esc(s.updateFailed)}</div>` : '') +
      (pair ? `<div class="pair">${pair}</div>` : '');
  }

  // fit tells the popover how tall the shown view is with nothing scrolled,
  // which it takes as its height, capped to the screen (popover.m).
  let fitted = 0;
  function fit() {
    const view = $('home').hidden ? $('settings') : $('home');
    view.style.maxHeight = 'none';
    const h = Math.ceil(view.getBoundingClientRect().height);
    view.style.maxHeight = '';
    if (h !== fitted && handlers.size) handlers.size.postMessage(h);
    fitted = h;
  }

  // render draws p, keeping what is typed and where the caret is.
  function render(p) {
    page = p;
    const focused = document.activeElement;
    const draftId = focused && focused.dataset ? focused.dataset.draft : null;
    const caret = draftId ? [focused.selectionStart, focused.selectionEnd] : null;
    document.querySelectorAll('[data-draft]').forEach((el) => (drafts[el.dataset.draft] = el.value));
    const status = $('status');
    status.hidden = !p.status.text;
    status.className = 'status ' + (p.status.state || '');
    status.textContent = p.status.text || '';
    status.title = p.status.detail || '';
    const term = $('terminal');
    term.disabled = !p.terminal;
    if (p.terminal) term.dataset.act = p.terminal;
    else delete term.dataset.act;
    // The corpus icon is faint while it cannot open here, its note why.
    const corpus = $('corpus');
    corpus.disabled = !p.corpus.action;
    corpus.title = p.corpus.note || p.corpus.label;
    if (p.corpus.action) corpus.dataset.act = p.corpus.action;
    else delete corpus.dataset.act;
    cards(p.cards);
    $('questions').innerHTML = questions(p.questions);
    $('loop').innerHTML = loop(p.loop);
    $('tasks').innerHTML = tasks(p.tasks);
    $('meetings').innerHTML = meetings(p.meetings);
    modes(p.capture);
    settings(p.settings);
    document.querySelectorAll('[data-draft]').forEach((el) => {
      el.value = drafts[el.dataset.draft] || '';
      if (el.dataset.draft === draftId) {
        el.focus();
        el.setSelectionRange(caret[0], caret[1]);
      }
    });
    fit();
  }

  function answer(id) {
    const q = page && page.questions.open.find((o) => o.id === id);
    const el = document.querySelector(`[data-draft="${CSS.escape(id)}"]`);
    if (!q || !el || !el.value.trim()) return;
    act(q.answer, el.value.trim()).then(() => {
      drafts[id] = '';
      el.value = '';
      flash('Answer sent');
    });
  }

  function submit() {
    const cur = page && page.capture.find((m) => m.id === mode);
    const words = $('words').value.trim();
    if (!cur || !words) return;
    act(cur.action, words).then(() => {
      $('words').value = '';
      grow($('words'));
      flash(mode === 'research' ? 'Research started' : 'Saved');
    });
  }

  const grow = (el) => {
    el.style.height = 'auto';
    el.style.height = Math.min(el.scrollHeight + 2, 84) + 'px';
    fit();
  };

  document.addEventListener('click', (e) => {
    const m = e.target.closest('[data-mode]');
    if (m) {
      mode = m.dataset.mode;
      modes(page.capture);
      $('words').focus();
    }
    const a = e.target.closest('[data-answer]');
    if (a) answer(a.dataset.answer);
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !$('confirm').hidden) {
      $('confirm-no').click();
      return;
    }
    const el = e.target;
    if (e.key !== 'Enter' || e.shiftKey || e.isComposing) return;
    if (el.id === 'words') {
      e.preventDefault();
      submit();
    } else if (el.dataset && el.dataset.draft) {
      e.preventDefault();
      answer(el.dataset.draft);
    }
  });
  document.addEventListener('input', (e) => {
    if (e.target.tagName === 'TEXTAREA') grow(e.target);
  });
  $('capture').addEventListener('submit', (e) => e.preventDefault());
  document.querySelectorAll('[data-glyph]').forEach((el) => (el.innerHTML = g(el.dataset.glyph)));
  $('gear').onclick = () => {
    $('home').hidden = true;
    $('settings').hidden = false;
    fit();
  };
  $('back').onclick = () => {
    $('settings').hidden = true;
    $('home').hidden = false;
    fit();
  };

  window.cappy = {
    render,
    // capture opens the home view on mode, its field focused: a hotkey's.
    capture(m) {
      $('settings').hidden = true;
      $('home').hidden = false;
      fit();
      mode = m;
      if (page) modes(page.capture);
      $('words').focus();
    },
    // dropping shows or hides the drop zone while a file hovers.
    dropping(on) {
      $('drop').hidden = !on;
      if (on) {
        $('settings').hidden = true;
        $('home').hidden = false;
      }
    },
    // dropped says how a drop stands, as Go reports it (menubar.Dropped):
    // narrating only once Go accepted the file, then done or why not.
    dropped(d) {
      const el = $('dropped');
      const say = {
        narrating: `Narrating ${d.name}…`,
        done: `${(d.path || '').split('/').pop()} is beside ${d.name}`,
        refused: `${d.name} not explained: ${d.reason}`,
        failed: `${d.name} not explained: ${d.reason}`,
      }[d.state];
      if (!say) return;
      el.className = 'dropped ' + d.state;
      el.textContent = say;
      el.title = d.path || d.reason || '';
      el.hidden = false;
      fit();
      clearTimeout(el.t);
      if (d.state !== 'narrating') el.t = setTimeout(() => ((el.hidden = true), fit()), 8000);
    },
    flash,
  };
  if (handler) post({ ui: 'ready' });
  else if (window.CAPPY_SAMPLE) render(window.CAPPY_SAMPLE);
})();
