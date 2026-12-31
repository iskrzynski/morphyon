'use strict';

const $ = (id) => document.getElementById(id);
const fields = ['language', 'server', 'listen', 'collect', 'source_models', 'excluded_projects', 'local_url', 'local_model'];
const lists = ['source_models', 'excluded_projects']; // w formularzu jeden wpis w wierszu

const views = ['przebiegi', 'zapytania', 'ustawienia'];

let english = {}; // tłumaczenia; puste, gdy panel jest po polsku

// Tłumaczy tekst i wstawia wartości w miejsce %s i %d.
function t(text, ...values) {
  return (english[text] ?? text).replace(/%[sd]/g, () => values.shift());
}

async function translatePage() {
  const root = document.documentElement;
  if (root.lang !== 'en') return;
  try {
    english = await (await fetch('en.json')).json();
  } catch {
    root.lang = 'pl';
    return;
  }
  const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  while (texts.nextNode()) {
    const text = texts.currentNode.data.trim();
    if (text) texts.currentNode.data = texts.currentNode.data.replace(text, () => t(text));
  }
  for (const e of document.querySelectorAll('[aria-label]')) e.setAttribute('aria-label', t(e.getAttribute('aria-label')));
}

function locale() {
  return document.documentElement.lang === 'en' ? 'en-GB' : 'pl-PL';
}

let saved = null;   // ustawienia, których Morphyon używa
let listening = ''; // adres, pod którym proxy działa teraz

// Rozmowa z Morphyonem. Zwraca treść odpowiedzi, a błędy z serwera przekazuje dalej razem z nią.
async function call(method, path, body) {
  let response;
  try {
    response = await fetch(path, {
      method,
      headers: body ? { 'Content-Type': 'application/json' } : {},
      body: body && JSON.stringify(body),
    });
  } catch {
    $('offline').hidden = false;
    throw new Error(t('Brak połączenia z Morphyonem.'));
  }
  $('offline').hidden = true;
  if (response.status === 401) showLogin(true);
  const answer = await response.json();
  if (!response.ok) {
    throw Object.assign(new Error(answer.message || t('Morphyon odrzucił zmiany.')), { fields: answer.fields || {} });
  }
  return answer;
}

function note(id, text = '', kind = '') {
  const element = $(id);
  element.textContent = text;
  element.className = 'note ' + kind;
}

function readForm() {
  const settings = {};
  for (const name of fields) {
    if (name === 'collect') settings[name] = $(name).checked;
    else if (lists.includes(name)) settings[name] = $(name).value.split('\n').map((line) => line.trim()).filter(Boolean);
    else settings[name] = $(name).value.trim();
  }
  return settings;
}

function fillForm(settings) {
  for (const name of fields) {
    if (name === 'collect') $(name).checked = settings[name];
    else if (lists.includes(name)) $(name).value = settings[name].join('\n');
    else $(name).value = settings[name];
  }
}

function changed() {
  const now = readForm();
  return saved !== null && fields.some((name) => JSON.stringify(now[name]) !== JSON.stringify(saved[name]));
}

// Pokazuje stan, w którym Morphyon jest teraz, a nie to, co wpisano w formularzu.
function showState() {
  $('route-morpheon').textContent = listening;
  $('route-server').textContent = saved.server || t('brak adresu');
  $('route-server').classList.toggle('missing', !saved.server);
  $('tool-address').textContent = 'http://' + listening.replace(/^(0\.0\.0\.0|\[::\])?:/, () => t('adres-tego-serwera') + ':');
  if (saved.listen !== listening) {
    note('listen-note', t('Morphyon działa jeszcze pod %s. Uruchom go ponownie, żeby zmienić adres.', listening), 'warn');
  } else {
    note('listen-note');
  }
}

function showChanges() {
  const dirty = changed();
  $('save').disabled = $('undo').disabled = !dirty;
  note('save-note', dirty ? t('Masz niezapisane zmiany.') : '');
}

function showErrors(errors) {
  for (const name of fields) {
    $(name).toggleAttribute('aria-invalid', false);
    if (errors[name]) {
      $(name).setAttribute('aria-invalid', 'true');
      note(name + '-note', errors[name], 'bad');
    }
  }
  const first = fields.find((name) => errors[name]);
  if (first) $(first).focus();
}

function accept(answer) {
  saved = answer.settings;
  listening = answer.listening;
  fillForm(saved);
  for (const name of ['language', 'server', 'source_models', 'excluded_projects', 'local_url']) note(name + '-note');
  showErrors({});
  showState();
  showChanges();
}

async function save(event) {
  event.preventDefault();
  $('save').disabled = true;
  try {
    accept(await call('PUT', 'api/settings', readForm()));
    if (saved.language !== document.documentElement.lang) {
      location.hash = 'ustawienia';
      location.reload(); // strona wczyta się od razu w nowym języku
      return;
    }
    note('save-note', t('Zapisano.'), 'good');
  } catch (error) {
    showChanges();
    const wrong = Object.keys(error.fields || {}).length > 0;
    if (wrong) showErrors(error.fields);
    note('save-note', wrong ? t('Popraw zaznaczone pola.') : t('Nie zapisano. %s', error.message), 'bad');
  }
}

async function check(button) {
  const field = button.dataset.source;
  button.disabled = true;
  note(field + '-note', t('Sprawdzam…'));
  try {
    const result = await call('POST', 'api/check/' + button.dataset.check, { url: $(field).value });
    note(field + '-note', result.message, result.ok ? 'good' : 'warn');
    if (button.dataset.check === 'local') {
      $('models').replaceChildren(...(result.models || []).map((name) => new Option(name, name)));
    }
  } catch (error) {
    note(field + '-note', t('Nie udało się sprawdzić. %s', error.message), 'bad');
  }
  button.disabled = false;
}

function duration(ms) {
  return ms < 1000 ? ms + ' ms' : (ms / 1000).toLocaleString(locale(), { maximumFractionDigits: 1 }) + ' s';
}

function row(entry) {
  const conversation = entry.skipped !== 'to nie rozmowa';
  const failed = entry.problem || entry.status >= 400;
  const cells = [
    [new Date(entry.time).toLocaleTimeString(locale())],
    [entry.method + ' ' + entry.path],
    [entry.model || '–'],
    [entry.problem ? t(entry.problem) : String(entry.status), failed && conversation ? 'bad' : ''],
    [duration(entry.ms), 'number'],
    [entry.skipped ? t('pominięte: %s', t(entry.skipped)) : t('zapisano'), entry.skipped ? 'quiet' : 'good'],
  ];
  const line = document.createElement('tr');
  for (const [text, kind] of cells) {
    const cell = line.insertCell();
    cell.textContent = text;
    if (kind) cell.className = kind;
  }
  return line;
}

async function showTraffic() {
  try {
    const state = await call('GET', 'api/traffic');
    $('empty').hidden = state.entries.length > 0;
    $('requests').hidden = state.entries.length === 0;
    $('counts').textContent = state.conversations === 0 ? ''
      : t('Od uruchomienia: rozmowy %d, z błędem %d, zapisane w bazie %d. Treści nie są zapisywane.', state.conversations, state.failed, state.saved);
    $('rows').replaceChildren(...state.entries.map(row));
  } catch {
    // o braku połączenia informuje już call()
  }
}

let runs = [];
let chosen = null;  // numer przebiegu, którego kroki widać
let shown = '';     // przebieg i chwila jego zmiany, dla których kroki są już na stronie

function runName(run) {
  return new Date(run.started).toLocaleString(locale(), { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
}

function element(tag, text, kind = '') {
  const e = document.createElement(tag);
  e.textContent = text;
  if (kind) e.className = kind;
  return e;
}

function runButton(run) {
  const button = element('button', '');
  button.type = 'button';
  button.dataset.run = run.id;
  button.setAttribute('aria-pressed', String(run.id === chosen));
  const counts = t('działania: %d', run.steps) + (run.failed ? ', ' + t('błędy: %d', run.failed) : '');
  button.append(element('strong', runName(run) + (run.subagent ? ` (${t('podagent')})` : '')), element('span', run.model), element('span', counts));
  button.addEventListener('click', () => { chosen = run.id; drawRuns(); showSteps(); });
  const item = document.createElement('li');
  item.append(button);
  return item;
}

function drawRuns() {
  const focused = document.activeElement?.dataset?.run;
  $('run-list').replaceChildren(...runs.map(runButton));
  if (focused) document.querySelector(`[data-run="${focused}"]`)?.focus();
}

async function showRuns() {
  try {
    const list = await call('GET', 'api/runs');
    note('runs-note');
    $('runs-empty').hidden = list.length > 0;
    $('runs').hidden = list.length === 0;
    if (JSON.stringify(list) !== JSON.stringify(runs)) {
      runs = list;
      if (!runs.some((run) => run.id === chosen)) chosen = runs[0]?.id ?? null;
      drawRuns();
    }
    await showSteps();
  } catch (error) {
    note('runs-note', error.message, 'bad');
  }
}

async function showSteps() {
  const run = runs.find((run) => run.id === chosen);
  if (!run || shown === run.id + ' ' + run.updated) return;
  const list = await call('GET', 'api/runs/' + run.id);
  if (run.id !== chosen) return; // w międzyczasie wybrano inny
  shown = run.id + ' ' + run.updated;
  $('run-title').textContent = runName(run) + (run.subagent ? ', ' + t('podagent') : '');
  $('run-steps').replaceChildren(...list.map((step) => {
    const item = document.createElement('li');
    item.append(element('b', t(step.action)), element('span', t(step.detail)), element('span', step.failed ? t('błąd') : t('ok'), step.failed ? 'bad' : 'quiet'));
    return item;
  }));
}

function view() {
  const wanted = location.hash.slice(1);
  if (views.includes(wanted)) return wanted;
  return saved && !saved.server ? 'ustawienia' : 'przebiegi'; // bez adresu serwera nic jeszcze nie działa
}

function showView() {
  for (const name of views) {
    $('view-' + name).hidden = name !== view();
    document.querySelector(`nav a[href="#${name}"]`).setAttribute('aria-current', name === view() ? 'page' : 'false');
  }
  refresh();
}

function refresh() {
  if (document.hidden || $('main').hidden) return;
  if (view() === 'przebiegi') showRuns();
  else showTraffic(); // w ustawieniach sprawdza przy okazji, czy Morphyon działa
}

function showLogin(needed) {
  const appears = needed && $('login').hidden;
  $('login').hidden = !needed;
  $('main').hidden = $('nav').hidden = $('route').hidden = needed;
  if (appears) $('login-name').focus();
}

// Wczytuje panel. Gdy nie ma logowania, call() pokaże formularz.
async function start() {
  try {
    const answer = await call('GET', 'api/settings');
    showLogin(false);
    if (!changed()) accept(answer); // po ponownym zalogowaniu niezapisane zmiany zostają
    showView();
  } catch {
    if ($('login').hidden) setTimeout(start, 2000); // Morphyon nie odpowiada
  }
}

async function logIn(event) {
  event.preventDefault();
  note('login-note');
  try {
    await call('POST', 'api/login', { name: $('login-name').value.trim(), password: $('login-password').value });
    $('login').reset();
    await start();
  } catch (error) {
    note('login-note', error.message, 'bad');
    $('login-password').select();
  }
}

async function changePassword(event) {
  event.preventDefault();
  note('password-note');
  try {
    await call('PUT', 'api/password', { current: $('password-current').value, next: $('password-next').value });
    $('password-form').reset();
    note('password-note', t('Hasło zmienione.'), 'good');
  } catch (error) {
    note('password-note', error.message, 'bad');
  }
}

$('login').addEventListener('submit', logIn);
$('password-form').addEventListener('submit', changePassword);
$('logout').addEventListener('click', async () => {
  try {
    await call('POST', 'api/logout');
    location.reload(); // usuwa ze strony wszystko, co było widać; o niezapisane zmiany zapyta przeglądarka
  } catch {
    // o braku połączenia informuje już call()
  }
});
$('form').addEventListener('input', showChanges);
$('form').addEventListener('submit', save);
$('undo').addEventListener('click', () => accept({ settings: saved, listening }));
for (const button of document.querySelectorAll('[data-check]')) {
  button.addEventListener('click', () => check(button));
}
$('copy').addEventListener('click', async () => {
  try {
    await navigator.clipboard.writeText($('tool-address').textContent);
    $('copy').textContent = t('Skopiowano');
  } catch {
    getSelection().selectAllChildren($('tool-address')); // bez dostępu do schowka zostaje Ctrl+C
    $('copy').textContent = t('Naciśnij Ctrl+C');
  }
  setTimeout(() => { $('copy').textContent = t('Kopiuj'); }, 2000);
});
addEventListener('beforeunload', (event) => { if (changed()) event.preventDefault(); });

addEventListener('hashchange', showView);

translatePage().then(start);
setInterval(refresh, 2000);
