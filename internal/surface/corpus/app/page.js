// The corpus page's one script, progressive enhancement only: every view
// renders and works without it, and the one state it keeps is the selection
// (at its end), in the browser alone. An element carrying
// data-copy copies that value to the clipboard when clicked or, where it is
// a link, instead of following it, and a link carrying data-copy-from the
// text its href answers; one named a button answers Enter and
// Space too. Where a meeting's recording plays, each turn's start time seeks
// it, and a copy says in words whether it worked, a status saying it to a
// screen reader too. A posted form's button, and the search form's, turns
// pending at once, since the page takes seconds to answer; a posted form is
// sent once, a search sent again for a corrected query. The query line's
// palette completes what is typed there, and its field tokens are drawn as
// pills (below). The Filter and Display menus and the syntax popover, native
// details whose choices are links, open one at a time and close on a click
// outside or Escape. j and k, and the arrows, walk a listing's rows; an
// action's data-key answers that key (at the end); and Escape
// closes the item open beside it (below). An article's TeX, each
// span of class math, is typeset where KaTeX loaded, and stays its source
// where it did not or cannot read it. A session's transcript gains a
// minimap (below). Nothing else: a
// transcript dropped anywhere on its card lands in the card's file input.
if (window.katex) {
  document.querySelectorAll(".math").forEach(function (span) {
    window.katex.render(span.textContent, span, { displayMode: span.classList.contains("math-display"), throwOnError: false });
  });
}
var player = document.getElementById("recording");
if (player) {
  document.querySelectorAll(".transcript p > strong:first-child").forEach(function (speaker) {
    var text = speaker.nextSibling;
    var match = text && text.nodeType === Node.TEXT_NODE && /^ · ([\d:.]+)(?:–[\d:.]+)?/.exec(text.data);
    if (!match) {
      return;
    }
    // The whole span is the link, though it seeks to where the turn starts.
    var seek = document.createElement("button");
    seek.type = "button";
    seek.className = "seek";
    seek.textContent = match[0].slice(3);
    seek.setAttribute("data-seek", match[1].split(":").reduce(function (seconds, part) {
      return seconds * 60 + Number(part);
    }, 0));
    text.data = text.data.slice(match[0].length);
    speaker.after(" · ", seek);
  });
  // The source's mark over the video goes once it plays.
  player.addEventListener("play", function () {
    player.parentElement.classList.add("playing");
  }, { once: true });
}
document.addEventListener("click", function (event) {
  var seek = event.target.closest("[data-seek]");
  if (seek && player) {
    player.currentTime = Number(seek.getAttribute("data-seek"));
    player.play();
    return;
  }
  // A link carrying data-copy-from copies the text its href answers, which
  // the server built:
  // the fetch is handed to the clipboard as a promise where the browser takes
  // one, so the click's permission outlasts it.
  var from = event.target.closest("[data-copy-from]");
  if (from && navigator.clipboard) {
    event.preventDefault();
    var text = fetch(from.href, { credentials: "same-origin" }).then(function (answer) {
      if (!answer.ok) {
        throw new Error(answer.status);
      }
      return answer.text();
    });
    var copied = window.ClipboardItem && navigator.clipboard.write ? navigator.clipboard.write([new ClipboardItem({
      "text/plain": text.then(function (words) {
        var plain = {};
        plain.type = "text/plain";
        return new Blob([words], plain);
      }),
    })]) : text.then(function (words) { return navigator.clipboard.writeText(words); });
    copied.then(function () {
      said(from, "copied", "Copied", 1500);
    }, function () {
      said(from, "copy-failed", "Copy failed: open the link", 4000);
    });
    return;
  }
  var target = event.target.closest("[data-copy]");
  if (target) {
    event.preventDefault();
    copyText(target.getAttribute("data-copy")).then(function () {
      said(target, "copied", "Copied", 1500);
    }, function () {
      said(target, "copy-failed", "Copy failed: select the text", 4000);
    });
  }
});
// copyText puts words on the clipboard, settling as it did or not. The
// Clipboard API is asked first; where the browser lacks it (an origin it does
// not count secure) or refuses it (a blocked or unanswerable permission), the
// older copy command over a selection still holds the click's permission, so
// a copy fails only where both refuse.
var copyText = function (words) {
  var byCommand = function () {
    var focused = document.activeElement;
    var area = document.createElement("textarea");
    area.value = words;
    area.setAttribute("readonly", "");
    area.setAttribute("aria-hidden", "true");
    area.style.position = "fixed";
    area.style.top = "0";
    area.style.left = "0";
    area.style.opacity = "0";
    document.body.appendChild(area);
    area.select();
    var done = false;
    try {
      done = document.execCommand("copy");
    } catch (e) {}
    area.remove();
    if (focused && focused.focus) {
      focused.focus({ preventScroll: true });
    }
    return done ? Promise.resolve() : Promise.reject(new Error("the browser refused the copy"));
  };
  if (!navigator.clipboard || !navigator.clipboard.writeText) {
    return byCommand();
  }
  return navigator.clipboard.writeText(words).catch(byCommand);
};
var copyStatus = document.createElement("p");
copyStatus.className = "copy-status";
copyStatus.setAttribute("role", "status");
document.body.appendChild(copyStatus);
// said marks target with kind, which the sheet draws as a word, and says words
// in the status, both for a while; a later copy's words are not cut short by
// an earlier one's clearing.
var saying = 0;
var said = function (target, kind, words, ms) {
  target.classList.remove("copied", "copy-failed");
  target.classList.add(kind);
  copyStatus.textContent = words;
  var turn = ++saying;
  setTimeout(function () {
    target.classList.remove(kind);
    if (turn === saying) {
      copyStatus.textContent = "";
    }
  }, ms);
};
document.addEventListener("submit", function (event) {
  var form = event.target;
  if (form.method !== "post" && !form.classList.contains("search")) {
    return;
  }
  if (form.hasAttribute("data-sent") && form.method === "post") {
    event.preventDefault();
    return;
  }
  form.setAttribute("data-sent", "");
  var button = event.submitter;
  if (button && button.classList.contains("control")) {
    button.setAttribute("aria-disabled", "true");
    button.setAttribute("aria-busy", "true");
  }
});
// A page come back to from history is as it was left, so a form sent from it
// is sendable again.
window.addEventListener("pageshow", function (event) {
  if (!event.persisted) {
    return;
  }
  document.querySelectorAll("form[data-sent]").forEach(function (form) {
    form.removeAttribute("data-sent");
    form.querySelectorAll("[aria-busy]").forEach(function (button) {
      button.removeAttribute("aria-disabled");
      button.removeAttribute("aria-busy");
    });
  });
});
// The menus and the syntax popover are native details: one is open at a
// time, and a click outside the open one closes it.
var popovers = "details.menu, details.syntax";
document.addEventListener("toggle", function (event) {
  if (event.target.matches && event.target.matches(popovers) && event.target.open) {
    document.querySelectorAll(popovers).forEach(function (other) {
      if (other !== event.target) {
        other.open = false;
      }
    });
  }
}, true);
document.addEventListener("click", function (event) {
  document.querySelectorAll("details.menu[open], details.syntax[open]").forEach(function (open) {
    if (!open.contains(event.target)) {
      open.open = false;
    }
  });
});
document.addEventListener("keydown", function (event) {
  var target = event.target.closest && event.target.closest("[data-copy][role=button]");
  if (target && (event.key === "Enter" || event.key === " ")) {
    event.preventDefault();
    target.click();
  }
});

// The query line's palette: cmd+k or ctrl+k focuses the line and opens it,
// and typing keeps it current. At a token boundary it offers the fields the
// line's parser accepts, the input's data-fields; after a field's colon, that
// field's values from the reader's own discovery answer, the input's
// data-palette, read once and only when first asked. Either is filtered by
// fuzzy, internal/query/app's Fuzzy as written here. Arrow keys move,
// Enter or a click completes the token, and Escape dismisses. It writes only
// the line: the form is still sent by its button or Enter, as without it.
var line = document.querySelector("input[data-palette]");
if (line) {
  var fields = line.getAttribute("data-fields").split(" ");
  var values = null;
  var asked = false;
  var palette = document.createElement("ul");
  var active = -1;
  var shown = [];
  palette.id = "query-palette";
  palette.className = "palette";
  palette.setAttribute("role", "listbox");
  palette.setAttribute("aria-label", "Complete the query");
  palette.hidden = true;
  line.parentNode.appendChild(palette);
  line.setAttribute("role", "combobox");
  line.setAttribute("aria-autocomplete", "list");
  line.setAttribute("aria-controls", palette.id);
  line.setAttribute("aria-expanded", "false");
  line.setAttribute("autocomplete", "off");

  // The line's pills: each complete token the grammar reads as a field term
  // naming one of data-fields, internal/query/app's Parse as written here,
  // is drawn as a pill beside the line, on load and as it is typed; a free
  // word, an unknown field, a bare "field:" or a token the caret is still in
  // stays text. The line keeps the rest, and a hidden input named query
  // carries the pills, in the order they were drawn, then the line: the same
  // terms, and so the same search, as the text they came from. A pill's
  // button, or Backspace at the line's start, removes it, and that is the
  // whole edit: the form is still sent by its button or Enter.
  var form = line.form;
  var sent = document.createElement("input");
  sent.type = "hidden";
  sent.name = "query";
  line.removeAttribute("name");
  line.after(sent);
  var box = document.createElement("div");
  box.className = "query-line";
  var drawn = document.createElement("ul");
  drawn.className = "query-pills";
  drawn.setAttribute("aria-label", "Narrowed by");
  line.before(box);
  box.append(drawn, line);
  // The clear button holds its slot at the field's end, shown while
  // anything is on the line, and takes every pill and the text off it.
  var clear = document.createElement("button");
  clear.type = "button";
  clear.className = "query-clear";
  clear.setAttribute("aria-label", "Clear the query");
  clear.textContent = "×";
  box.after(clear);
  clear.addEventListener("click", function () {
    pills = [];
    line.value = "";
    draw();
    sync();
    line.focus();
  });
  box.addEventListener("mousedown", function (event) {
    if (event.target === box || event.target === drawn) {
      event.preventDefault();
      line.focus();
    }
  });
  var pills = [];

  // tokens is internal/query/app's tokenize and term: whitespace
  // separates, a quote holds a phrase together, a leading minus negates,
  // and the first colon before any quote names a field where text precedes
  // it and a value, or a quote, follows. Each token keeps where it lay.
  var tokens = function (text) {
    var out = [];
    var cur = null;
    var inQuote = false;
    var begin = function (at) {
      if (!cur) {
        cur = { start: at, text: "", negated: false, colon: -1, quoted: false, quotedFrom: 0 };
      }
    };
    for (var i = 0; i < text.length; i++) {
      var c = text.charAt(i);
      if (c === '"') {
        begin(i);
        if (!cur.quoted) {
          cur.quoted = true;
          cur.quotedFrom = cur.text.length;
        }
        inQuote = !inQuote;
      } else if (/\s/.test(c) && !inQuote) {
        if (cur) {
          cur.end = i;
          out.push(cur);
          cur = null;
        }
      } else if (c === "-" && !inQuote && !cur) {
        begin(i);
        cur.negated = true;
      } else {
        begin(i);
        if (c === ":" && !cur.quoted && cur.colon < 0) {
          cur.colon = cur.text.length;
        }
        cur.text += c;
      }
    }
    if (cur) {
      cur.end = text.length;
      cur.open = inQuote;
      out.push(cur);
    }
    return out.map(function (token) {
      var value = token.colon > 0 ? token.text.slice(token.colon + 1) : "";
      if (token.colon > 0 && (value !== "" || (token.quoted && token.quotedFrom > token.colon))) {
        token.field = token.text.slice(0, token.colon);
        token.value = value;
      }
      token.raw = text.slice(token.start, token.end);
      return token;
    });
  };

  var sync = function () {
    sent.value = pills.map(function (pill) { return pill.raw; }).concat(line.value.trim()).join(" ").trim();
    box.parentNode.toggleAttribute("data-filled", pills.length > 0 || line.value !== "");
  };

  var draw = function () {
    drawn.textContent = "";
    pills.forEach(function (pill, i) {
      var item = document.createElement("li");
      item.className = "pill query-pill";
      var field = document.createElement("span");
      field.className = "query-pill-field";
      field.textContent = (pill.negated ? "not " : "") + pill.field;
      var value = document.createElement("span");
      value.className = "query-pill-value";
      value.textContent = pill.value;
      var remove = document.createElement("button");
      remove.type = "button";
      remove.className = "query-pill-remove";
      remove.setAttribute("aria-label", "Remove " + pill.raw);
      remove.textContent = "×";
      remove.addEventListener("click", function () { removePill(i); });
      remove.addEventListener("keydown", function (event) {
        if (event.key === "Backspace" || event.key === "Delete") {
          event.preventDefault();
          removePill(i);
        }
      });
      item.append(field, value, remove);
      drawn.appendChild(item);
    });
    drawn.hidden = pills.length === 0;
  };

  // removePill takes pill i off the line; focus goes to the pill before it,
  // or to the line where none is.
  var removePill = function (i) {
    pills.splice(i, 1);
    draw();
    sync();
    var before = drawn.children[i - 1];
    (before ? before.querySelector("button") : line).focus();
  };

  // absorb draws as pills the line's complete tokens that name a field,
  // taking each and the space after it out of the line; on load every token
  // is complete but one whose quote never closed, while typing only one the
  // caret has left behind a space. Removing whole tokens leaves every other
  // token as it was, since a token ends only outside quotes.
  var absorb = function (loading) {
    var text = line.value;
    var caret = line.selectionStart === null ? text.length : line.selectionStart;
    var kept = "";
    var from = 0;
    var moved = caret;
    tokens(text).forEach(function (token) {
      var complete = !token.open && (loading || caret < token.start || caret > token.end);
      if (!complete || token.field === undefined || fields.indexOf(token.field.toLowerCase()) === -1) {
        return;
      }
      var stop = token.end;
      while (stop < text.length && /\s/.test(text.charAt(stop))) {
        stop++;
      }
      kept += text.slice(from, token.start);
      moved -= Math.max(0, Math.min(caret, stop) - token.start);
      from = stop;
      pills.push({ raw: token.raw, field: token.field.toLowerCase(), value: token.value, negated: token.negated });
    });
    if (from > 0) {
      line.value = kept + text.slice(from);
      if (document.activeElement === line) {
        line.setSelectionRange(moved, moved);
      }
      draw();
    }
    sync();
  };

  line.addEventListener("keydown", function (event) {
    if (event.key === "Backspace" && pills.length && line.selectionStart === 0 && line.selectionEnd === 0) {
      event.preventDefault();
      pills.pop();
      draw();
      sync();
    }
  });
  if (form) {
    form.addEventListener("submit", sync);
  }
  absorb(true);
  draw();

  var fuzzy = function (needle, haystack) {
    var n = Array.from(needle.toLowerCase());
    var h = Array.from(haystack.toLowerCase());
    if (n.length === 0 || h.join("").indexOf(n.join("")) !== -1) {
      return true;
    }
    var limit = 2 * n.length;
    for (var start = 0; start < h.length; start++) {
      if (h[start] !== n[0]) {
        continue;
      }
      var i = 1;
      for (var end = start + 1; end < h.length && end - start < limit && i < n.length; end++) {
        if (h[end] === n[i]) {
          i++;
        }
      }
      if (i === n.length) {
        return true;
      }
    }
    return false;
  };

  // token is the word the caret ends: where it starts, its sign, and its
  // field and partial value where it has a colon.
  var token = function () {
    var caret = line.selectionStart === null ? line.value.length : line.selectionStart;
    var start = line.value.lastIndexOf(" ", caret - 1) + 1;
    var text = line.value.slice(start, caret);
    var sign = text.charAt(0) === "-" ? "-" : "";
    text = text.slice(sign.length);
    var colon = text.indexOf(":");
    return {
      start: start,
      end: caret,
      sign: sign,
      field: colon === -1 ? null : text.slice(0, colon).toLowerCase(),
      partial: colon === -1 ? text : text.slice(colon + 1).replace(/^"/, ""),
    };
  };

  var close = function () {
    palette.hidden = true;
    line.setAttribute("aria-expanded", "false");
    line.removeAttribute("aria-activedescendant");
    active = -1;
    shown = [];
  };

  var select = function (index) {
    active = index;
    line.removeAttribute("aria-activedescendant");
    Array.prototype.forEach.call(palette.children, function (item, i) {
      item.setAttribute("aria-selected", i === index ? "true" : "false");
      if (i === index) {
        line.setAttribute("aria-activedescendant", item.id);
        item.scrollIntoView({ block: "nearest" });
      }
    });
  };

  // update draws what the token at the caret may become; forced opens it
  // on an empty token too, as cmd+k does.
  var update = function (forced) {
    var at = token();
    var offers = [];
    if (at.field === null) {
      if (at.partial !== "" || forced) {
        offers = fields.filter(function (field) { return fuzzy(at.partial, field); }).map(function (field) {
          return { text: at.sign + field + ":", label: field + ":", field: true };
        });
      }
    } else if (values && values[at.field]) {
      offers = values[at.field].filter(function (value) { return fuzzy(at.partial, value); }).slice(0, 50).map(function (value) {
        var typed = /\s/.test(value) ? '"' + value + '"' : value;
        return { text: at.sign + at.field + ":" + typed + " ", label: value, field: false };
      });
    } else if (fields.indexOf(at.field) !== -1 && !asked) {
      ask();
    }
    palette.textContent = "";
    shown = offers;
    if (offers.length === 0) {
      close();
      return;
    }
    offers.forEach(function (offer, i) {
      var item = document.createElement("li");
      item.id = "query-palette-" + i;
      item.setAttribute("role", "option");
      item.textContent = offer.label;
      if (offer.field) {
        var hint = document.createElement("span");
        hint.className = "hint";
        hint.textContent = "field";
        item.appendChild(hint);
      }
      item.addEventListener("mousedown", function (event) {
        event.preventDefault();
        complete(i);
      });
      palette.appendChild(item);
    });
    palette.hidden = false;
    line.setAttribute("aria-expanded", "true");
    // A field typed bare is a word until chosen, so Enter still searches
    // for it; after a colon, or opened by cmd+k, the first offer is chosen.
    select(forced || at.field !== null ? 0 : -1);
  };

  // ask reads the reader's discovery answer once; a failure leaves the
  // palette offering fields alone, the line working as typed.
  var ask = function () {
    asked = true;
    fetch(line.getAttribute("data-palette"), { credentials: "same-origin", headers: { Accept: "application/json" } })
      .then(function (response) { return response.ok ? response.json() : null; })
      .then(function (answer) {
        values = answer && answer.fields ? answer.fields : {};
        if (document.activeElement === line) {
          update(false);
        }
      })
      .catch(function () { values = {}; });
  };

  var complete = function (index) {
    var offer = shown[index];
    var at = token();
    var rest = line.value.slice(at.end).replace(/^\S*/, "");
    line.value = line.value.slice(0, at.start) + offer.text + rest;
    var caret = at.start + offer.text.length;
    line.setSelectionRange(caret, caret);
    line.focus();
    absorb(false);
    update(false);
  };

  line.addEventListener("input", function () {
    absorb(false);
    update(false);
  });
  line.addEventListener("blur", close);
  line.addEventListener("keydown", function (event) {
    if (palette.hidden) {
      return;
    }
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      var step = event.key === "ArrowDown" ? 1 : shown.length - 1;
      select(active === -1 ? (step === 1 ? 0 : shown.length - 1) : (active + step) % shown.length);
    } else if (event.key === "Enter" && active !== -1) {
      event.preventDefault();
      complete(active);
    } else if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      close();
    }
  });
  document.addEventListener("keydown", function (event) {
    if ((event.metaKey || event.ctrlKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === "k") {
      event.preventDefault();
      if (document.activeElement !== line) {
        line.focus();
        line.setSelectionRange(line.value.length, line.value.length);
      }
      update(true);
    }
  });
}

// j and k, and the arrows where no other control has focus, walk the
// listing lane's rows from the one open, each focused in turn and so drawn as
// its focus draws it; Enter follows the focused row as any link, and Escape
// lets go of it, or with none focused closes the open popover, then the
// open item (the lane's close link). Typing in a field keeps its letters.
// The open row is scrolled into its lane on load.
var listLane = document.querySelector(".lane-list") || document;
var openRow = listLane.querySelector(".row[aria-current]");
if (openRow) {
  scrollInLane(openRow, "nearest");
}

// scrollInLane brings el into view by scrolling the lane that scrolls it
// alone, never the page, which scrollIntoView would move too; where the lanes
// stack and the page scrolls, the page.
function scrollInLane(el, block) {
  for (var box = el.parentElement; box && box !== document.body; box = box.parentElement) {
    var overflow = getComputedStyle(box).overflowY;
    if ((overflow === "auto" || overflow === "scroll") && box.scrollHeight > box.clientHeight) {
      var top = el.getBoundingClientRect().top - box.getBoundingClientRect().top + box.scrollTop;
      var bottom = top + el.offsetHeight;
      if (block === "start") box.scrollTop = top;
      else if (block === "center") box.scrollTop = top - (box.clientHeight - el.offsetHeight) / 2;
      else if (top < box.scrollTop) box.scrollTop = top;
      else if (bottom > box.scrollTop + box.clientHeight) box.scrollTop = bottom - box.clientHeight;
      return;
    }
  }
  el.scrollIntoView({ block: block });
}
document.addEventListener("keydown", function (event) {
  if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey || (event.target.closest && event.target.closest("input, textarea, select, [contenteditable]"))) {
    return;
  }
  var rows = Array.prototype.slice.call(listLane.querySelectorAll(".list .row"));
  var at = rows.indexOf(document.activeElement);
  var arrow = (event.key === "ArrowDown" || event.key === "ArrowUp") && (at !== -1 || document.activeElement === document.body);
  if ((event.key === "j" || event.key === "k" || arrow) && rows.length) {
    event.preventDefault();
    var step = event.key === "j" || event.key === "ArrowDown" ? 1 : -1;
    if (at === -1) {
      at = rows.indexOf(openRow);
    }
    rows[at === -1 ? (step === 1 ? 0 : rows.length - 1) : Math.min(rows.length - 1, Math.max(0, at + step))].focus();
  } else if (event.key === "Escape" && at !== -1) {
    rows[at].blur();
  } else if (event.key === "Escape") {
    var popover = document.querySelector("details.menu[open], details.syntax[open]");
    var close = document.querySelector(".lane-close");
    if (popover) {
      popover.open = false;
      popover.querySelector("summary").focus();
    } else if (close) {
      window.location.href = close.href;
    }
  }
});

// A file dragged over a drop zone, a whole card, marks it the target before
// it lands, which stretches its native file input over the card (the sheet)
// to take the drop itself; a leave into its own child is no leave.
Array.prototype.forEach.call(document.querySelectorAll(".drop"), function (drop) {
  drop.addEventListener("dragover", function () {
    drop.setAttribute("data-over", "");
  });
  drop.addEventListener("dragleave", function (event) {
    if (!drop.contains(event.relatedTarget)) {
      drop.removeAttribute("data-over");
    }
  });
  drop.addEventListener("drop", function () {
    drop.removeAttribute("data-over");
  });
});

// A session's minimap: a slim bar at the content lane's edge, which the sheet
// draws on wide screens only, holding a mark where each turn of the
// transcript lies, the person's prompts strongest, and a box over what is in
// view, as its lane or the window scrolls. A mark, a prompt's a button,
// scrolls its turn into view; a fold opened or the window resized draws the
// marks again. A meeting's transcript gains the same, each turn's mark in its
// speaker's colour.
var conversation = document.querySelector(".conversation") || document.querySelector(".transcript");
if (conversation) {
  var minimap = document.createElement("nav");
  minimap.className = "minimap";
  minimap.setAttribute("aria-label", "Transcript overview");
  // At the content lane's edge, its box what that lane shows of the turns.
  (conversation.closest(".lane-reader") || document.body).appendChild(minimap);
  var lane = conversation.closest(".lane-content");
  var inView = document.createElement("span");
  inView.className = "mark-view";
  var placeInView = function () {
    var box = conversation.getBoundingClientRect();
    var shown = lane ? lane.getBoundingClientRect() : { top: 0, height: window.innerHeight };
    inView.style.top = Math.max(0, (shown.top - box.top) / box.height) * 100 + "%";
    inView.style.height = Math.min(1, shown.height / box.height) * 100 + "%";
  };
  var drawMinimap = function () {
    var box = conversation.getBoundingClientRect();
    minimap.textContent = "";
    minimap.appendChild(inView);
    Array.prototype.forEach.call(conversation.children, function (turn) {
      var speaker = turn.querySelector(":scope > strong.speaker");
      var kind = speaker ? "speaker" : (/\bturn-(person|agent|assistant|tool)\b/.exec(turn.className) || [])[1] || "agent";
      if (kind === "agent" && conversation.classList.contains("transcript")) {
        return;
      }
      var mark = document.createElement(kind === "person" ? "button" : "span");
      mark.className = "mark-" + kind;
      if (speaker) {
        mark.style.background = speaker.style.color;
        mark.title = speaker.textContent;
      }
      mark.style.top = ((turn.getBoundingClientRect().top - box.top) / box.height) * 100 + "%";
      if (kind === "person") {
        mark.type = "button";
        mark.title = turn.textContent.replace(/\s+/g, " ").trim().slice(0, 80);
        mark.setAttribute("aria-label", "Prompt: " + mark.title);
      }
      mark.addEventListener("click", function () {
        scrollInLane(turn, "start");
      });
      minimap.appendChild(mark);
    });
    placeInView();
  };
  drawMinimap();
  // A Slack thread opens on the message it was captured for, its replies around it.
  var picked = document.getElementById("picked");
  if (picked) scrollInLane(picked, "center");
  conversation.addEventListener("toggle", drawMinimap, true);
  window.addEventListener("resize", drawMinimap);
  document.addEventListener("scroll", placeInView, { passive: true, capture: true });
}
// The selection: locators picked by a row's checkbox or a shown item's Select,
// kept in localStorage so it outlives navigation and reloads, and downloaded
// together through the header's Context pack (/pack). Storage refused or
// absent leaves the selection to this page alone; without script none is drawn
// ([data-picks]), and the pack only once something is picked ([data-picked]).
var picked = [];
try {
  picked = JSON.parse(localStorage.getItem("mario.picked") || "[]");
} catch (e) {}
function drawPicked() {
  try {
    localStorage.setItem("mario.picked", JSON.stringify(picked));
  } catch (e) {}
  document.documentElement.setAttribute("data-picks", "");
  document.documentElement.toggleAttribute("data-picked", picked.length > 0);
  document.querySelectorAll(".pick").forEach(function (box) {
    box.checked = picked.indexOf(box.value) !== -1;
  });
  document.querySelectorAll(".pick-open").forEach(function (button) {
    var on = picked.indexOf(button.value) !== -1;
    button.setAttribute("aria-pressed", on);
    button.querySelector(".pick-word").textContent = on ? "Selected" : "Select";
  });
  document.querySelectorAll(".pack").forEach(function (pack) {
    pack.querySelector(".pack-count").textContent = picked.length;
    pack.querySelector(".pack-get").href = "pack?" + picked.map(function (locator) {
      return "locator=" + encodeURIComponent(locator);
    }).join("&");
  });
}
function togglePicked(locator) {
  var at = picked.indexOf(locator);
  if (at === -1) picked.push(locator);
  else picked.splice(at, 1);
  drawPicked();
}
document.addEventListener("change", function (event) {
  if (event.target.matches(".pick")) togglePicked(event.target.value);
});
document.addEventListener("click", function (event) {
  var button = event.target.closest && event.target.closest(".pick-open, .pack-clear");
  if (!button) return;
  if (button.matches(".pick-open")) return togglePicked(button.value);
  picked = [];
  drawPicked();
});
// x on a focused row picks it, as Linear's does.
document.addEventListener("keydown", function (event) {
  var box = event.key === "x" && !event.metaKey && !event.ctrlKey && !event.altKey && event.target.matches && event.target.matches(".row") && event.target.parentElement.querySelector(".pick");
  if (box) {
    event.preventDefault();
    togglePicked(box.value);
  }
});
// An action carrying data-key answers that key, typed outside a field with
// no modifier: x selects the open item (a focused row's x, above, wins), m
// copies its Markdown and d downloads it.
document.addEventListener("keydown", function (event) {
  if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey || (event.target.closest && event.target.closest("input, textarea, select, [contenteditable]"))) {
    return;
  }
  var action = /^[a-z]$/.test(event.key) && document.querySelector('[data-key="' + event.key + '"]');
  if (action && action.offsetParent !== null) {
    event.preventDefault();
    action.click();
  }
});
window.addEventListener("storage", function (event) {
  if (event.key !== "mario.picked") return;
  try {
    picked = JSON.parse(event.newValue || "[]");
  } catch (e) {}
  drawPicked();
});
drawPicked();
