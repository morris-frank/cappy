// The merge review's keys: j and k move between pairs, y and n press the
// focused pair's button of that key, s skips it, recording nothing, and u
// brings the last skipped pair back. Every decision is still its form, which
// posts without this script; a key held down or pressed twice posts once, and
// the pressed button stays marked until the next page answers.
(() => {
  const pairs = () => [...document.querySelectorAll("[data-pair]:not([hidden])")];
  const skipped = [];
  let at = 0;
  let sent = false;
  const status = document.createElement("p");
  status.setAttribute("role", "status");
  status.className = "skipped";
  document.querySelector("main, body").prepend(status);
  const focus = (index) => {
    const all = pairs();
    if (all.length === 0) return;
    at = Math.max(0, Math.min(index, all.length - 1));
    all.forEach((pair, n) => pair.classList.toggle("focus", n === at));
    all[at].scrollIntoView({ block: "nearest" });
  };
  const say = () => {
    status.replaceChildren();
    if (skipped.length === 0) return;
    const undo = document.createElement("button");
    undo.type = "button";
    undo.className = "control control-text";
    undo.dataset.key = "u";
    undo.innerHTML = "<kbd>u</kbd> undo";
    status.append("Skipped, nothing recorded.", undo);
  };
  const skip = (pair) => {
    if (!pair) return;
    pair.hidden = true;
    skipped.push(pair);
    say();
    focus(at);
  };
  const unskip = () => {
    const pair = skipped.pop();
    if (!pair) return;
    pair.hidden = false;
    say();
    focus(pairs().indexOf(pair));
  };
  document.addEventListener("submit", (event) => {
    if (sent) {
      event.preventDefault();
      return;
    }
    sent = true;
    if (event.submitter) event.submitter.setAttribute("aria-disabled", "true");
  });
  window.addEventListener("pageshow", (event) => {
    if (!event.persisted) return;
    sent = false;
    document.querySelectorAll("[aria-disabled]").forEach((button) => button.removeAttribute("aria-disabled"));
  });
  document.addEventListener("keydown", (event) => {
    if (event.ctrlKey || event.metaKey || event.altKey || event.isComposing) return;
    if (event.target instanceof Element && event.target.closest("input, textarea, select, [contenteditable]")) return;
    const pair = pairs()[at];
    switch (event.key) {
      case "j":
        focus(at + 1);
        break;
      case "k":
        focus(at - 1);
        break;
      case "y":
      case "n": {
        const button = pair && pair.querySelector(`button[data-key="${event.key}"]:not([disabled])`);
        if (button && !sent) button.form.requestSubmit(button);
        break;
      }
      case "s":
        skip(pair);
        break;
      case "u":
        unskip();
        break;
      default:
        return;
    }
    event.preventDefault();
  });
  document.addEventListener("click", (event) => {
    const button = event.target instanceof Element && event.target.closest("button[data-key]");
    if (!button) return;
    if (button.dataset.key === "s") skip(button.closest("[data-pair]"));
    if (button.dataset.key === "u") unskip();
  });
  focus(0);
})();
