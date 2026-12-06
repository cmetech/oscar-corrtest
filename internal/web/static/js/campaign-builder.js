(function () {
  'use strict';
  // Scenario builder (OSC-496): the form edits a JSON model; the service
  // validates it and renders the read-only YAML pane, so every field error
  // comes from the same decoder the save and the CLI use.
  var root = document.querySelector('[data-campaign-builder]');
  if (!root) return;
  var STEP_TYPES = ['create-rule', 'create-policy', 'send-alert', 'wait-until', 'check-alert', 'check-ticket', 'check-notification', 'cleanup', 'api-call'];
  var form = root.querySelector('[data-builder-form]');
  var yamlPane = root.querySelector('[data-builder-yaml]');
  var yamlEdit = root.querySelector('[data-builder-yaml-edit]');
  var errBox = root.querySelector('[data-builder-error]');
  var statusBox = root.querySelector('[data-builder-status]');
  var saveBtn = root.querySelector('[data-builder-save]');
  var startBtn = root.querySelector('[data-builder-start]');
  var model = null, valid = false, savedRef = '', timer = 0;

  function api(method, url, body) {
    return fetch(url, { method: method, headers: body ? { 'Content-Type': 'application/json' } : {}, body: body ? JSON.stringify(body) : undefined, credentials: 'same-origin' })
      .then(function (r) { return r.json().then(function (j) { if (!r.ok) throw new Error((j.error && j.error.message) || r.statusText); return j.data; }); });
  }
  function showError(msg) { errBox.textContent = msg || ''; errBox.hidden = !msg; }
  function el(tag, attrs, text) {
    var n = document.createElement(tag);
    Object.keys(attrs || {}).forEach(function (k) { n.setAttribute(k, attrs[k]); });
    if (text !== undefined) n.textContent = text;
    return n;
  }
  function setValid(ok) { valid = ok; saveBtn.disabled = !ok; }
  function invalidateSaved() { savedRef = ''; startBtn.disabled = true; }

  // preview sends the model (or the YAML when editing as YAML) and shows the result.
  function preview(body) {
    invalidateSaved();
    return api('POST', '/api/v1/campaign/scenario-preview', body).then(function (d) {
      showError('');
      setValid(true);
      if (!yamlEdit.checked) yamlPane.value = d.source;
      if (body.source !== undefined) { model = d.model; render(); }
    }, function (e) { setValid(false); showError(e.message); });
  }
  function changed() { clearTimeout(timer); timer = setTimeout(function () { preview({ model: model }); }, 250); }

  function render() {
    root.querySelectorAll('[data-field]').forEach(function (i) { i.value = model[i.getAttribute('data-field')] || ''; });
    var lanes = root.querySelector('[data-builder-lanes]');
    lanes.replaceChildren();
    Object.keys(model.lanes || {}).forEach(function (name) {
      var li = el('li', {}, name + ' ');
      var rm = el('button', { type: 'button', class: 'secondary-button', 'aria-label': 'Remove lane ' + name }, 'Remove');
      rm.addEventListener('click', function () { delete model.lanes[name]; render(); changed(); });
      li.appendChild(rm);
      lanes.appendChild(li);
    });
    ['setup', 'checks', 'teardown'].forEach(function (section) {
      var body = root.querySelector('[data-builder-steps="' + section + '"]');
      body.replaceChildren();
      (model[section] || []).forEach(function (step, i) {
        var tr = el('tr');
        [['name', 'input'], ['type', 'select'], ['when', 'select'], ['timeout', 'input']].forEach(function (f) {
          var td = el('td'), input;
          if (f[1] === 'select') {
            input = el('select', { 'aria-label': section + ' step ' + (i + 1) + ' ' + f[0] });
            var opts = f[0] === 'type' ? STEP_TYPES : ['', 'during', 'after'];
            opts.forEach(function (o) { var op = el('option', { value: o }, o || 'default'); if ((step[f[0]] || '') === o) op.selected = true; input.appendChild(op); });
          } else {
            input = el('input', { 'aria-label': section + ' step ' + (i + 1) + ' ' + f[0], autocomplete: 'off', placeholder: f[0] === 'timeout' ? '1m' : '' });
            input.value = step[f[0]] || '';
          }
          input.addEventListener('change', function () {
            if (input.value) step[f[0]] = input.value; else delete step[f[0]];
            changed();
          });
          td.appendChild(input);
          tr.appendChild(td);
        });
        var td = el('td');
        var rm = el('button', { type: 'button', class: 'secondary-button', 'aria-label': 'Remove ' + section + ' step ' + (i + 1) }, 'Remove');
        rm.addEventListener('click', function () { model[section].splice(i, 1); if (!model[section].length) delete model[section]; render(); changed(); });
        td.appendChild(rm);
        tr.appendChild(td);
        body.appendChild(tr);
      });
    });
  }

  root.querySelector('[data-builder-clone]').addEventListener('submit', function (ev) {
    ev.preventDefault();
    var from = ev.target.elements.from.value.trim();
    api('GET', '/api/v1/campaign/scenario-sources/' + encodeURIComponent(from)).then(function (d) {
      model = d.model;
      model.id = String(model.id || 'scenario').replace(/@.*/, '') + '-copy';
      model.custom = true;
      form.disabled = false;
      statusBox.textContent = 'Cloned ' + from + '. Edit, then save a new version.';
      render();
      preview({ model: model });
    }, function (e) { showError(e.message); });
  });
  root.querySelectorAll('[data-field]').forEach(function (i) {
    i.addEventListener('change', function () { model[i.getAttribute('data-field')] = i.value; changed(); });
  });
  root.querySelector('[data-builder-lane-add]').addEventListener('change', function (ev) {
    var name = ev.target.value;
    if (!name || !model) return;
    model.lanes = model.lanes || {};
    if (!model.lanes[name]) model.lanes[name] = {};
    ev.target.value = '';
    render();
    changed();
  });
  root.querySelectorAll('[data-builder-step-add]').forEach(function (b) {
    b.addEventListener('click', function () {
      var section = b.getAttribute('data-builder-step-add');
      model[section] = model[section] || [];
      model[section].push({ name: section + '-' + (model[section].length + 1), type: section === 'checks' ? 'check-alert' : 'cleanup' });
      render();
      changed();
    });
  });
  yamlEdit.addEventListener('change', function () {
    yamlPane.readOnly = !yamlEdit.checked;
    form.disabled = yamlEdit.checked || !model;
    if (!yamlEdit.checked && model) preview({ source: yamlPane.value });
  });
  yamlPane.addEventListener('input', function () {
    if (!yamlEdit.checked) return;
    clearTimeout(timer);
    timer = setTimeout(function () { preview({ source: yamlPane.value }); }, 400);
  });
  saveBtn.addEventListener('click', function () {
    if (!valid) return;
    api('POST', '/api/v1/campaign/scenarios', { source: yamlPane.value }).then(function (d) {
      savedRef = d.ref;
      startBtn.disabled = false;
      statusBox.textContent = (d.created ? 'Saved ' : 'Unchanged, already saved as ') + d.ref + '.';
    }, function (e) { setValid(false); showError(e.message); });
  });
  // Start goes through the service's saved-version start API (AC-0).
  startBtn.addEventListener('click', function () {
    if (!savedRef) return;
    startBtn.disabled = true;
    api('POST', '/api/v1/campaign/runs', { scenario: savedRef, runBy: 'human', trigger: 'ui' }).then(function (c) {
      location.href = '/campaigns/' + encodeURIComponent(c.ID);
    }, function (e) { startBtn.disabled = false; showError(e.message); });
  });
}());
