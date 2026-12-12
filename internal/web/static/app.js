'use strict';

const state = {
  subnets: [],
  hosts: [],
  stats: {},
  version: '',
  selectedId: null,
  query: '',
};

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

async function api(path, options = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    ...options,
  });
  if (res.status === 204) return null;
  const text = await res.text();
  let body = null;
  if (text) {
    try { body = JSON.parse(text); } catch { body = { error: text }; }
  }
  if (!res.ok) {
    const err = new Error((body && body.error) || res.statusText);
    err.status = res.status;
    throw err;
  }
  return body;
}

let toastTimer = null;
function toast(message, isError = false) {
  const el = $('#toast');
  el.textContent = message;
  el.classList.toggle('error', isError);
  el.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.hidden = true; }, isError ? 6000 : 3000);
}

/* ---------- address helpers (IPv4 only, the map is drawn for v4) ---------- */

function ipToInt(ip) {
  const parts = String(ip).split('.');
  if (parts.length !== 4) return null;
  let n = 0;
  for (const part of parts) {
    const v = Number(part);
    if (!Number.isInteger(v) || v < 0 || v > 255) return null;
    n = n * 256 + v;
  }
  return n;
}

function intToIp(n) {
  return [(n >>> 24) & 255, (n >>> 16) & 255, (n >>> 8) & 255, n & 255].join('.');
}

function subnetRange(cidr) {
  const [addr, bitsText] = String(cidr).split('/');
  const base = ipToInt(addr);
  const bits = Number(bitsText);
  if (base === null || !Number.isInteger(bits) || bits < 0 || bits > 32) return null;
  const size = Math.pow(2, 32 - bits);
  const net = Math.floor(base / size) * size;
  let first, last;
  if (bits >= 31) { first = net; last = net + size - 1; }
  else { first = net + 1; last = net + size - 2; }
  return { first, last, usable: last - first + 1 };
}

function timeAgo(iso) {
  if (!iso) return '';
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) return '';
  const diff = Math.round((Date.now() - then) / 1000);
  if (diff < 60) return 'just now';
  if (diff < 3600) return Math.floor(diff / 60) + 'm ago';
  if (diff < 86400) return Math.floor(diff / 3600) + 'h ago';
  if (diff < 86400 * 30) return Math.floor(diff / 86400) + 'd ago';
  return new Date(iso).toLocaleDateString();
}

function escapeHTML(value) {
  return String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[ch]));
}

function formatCount(n) {
  return Number(n).toLocaleString('en-US');
}

/* ------------------------------- rendering ------------------------------- */

function selectedSubnet() {
  return state.subnets.find((s) => s.id === state.selectedId) || null;
}

function hostsForSubnet(id) {
  return state.hosts.filter((h) => h.subnet_id === id);
}

function render() {
  $('#version').textContent = state.version ? 'v' + state.version : '';
  $('#subnet-count').textContent = state.subnets.length;
  renderSidebar();
  renderStats();
  const subnet = selectedSubnet();
  const hasSubnets = state.subnets.length > 0;
  $('#empty').hidden = hasSubnets;
  $('#detail').hidden = !hasSubnets;
  if (subnet) {
    renderSubnetHeader(subnet);
    renderGrid(subnet);
    renderHostTable(subnet);
  }
  renderMatches();
}

function renderSidebar() {
  const list = $('#subnet-list');
  list.innerHTML = '';
  for (const subnet of state.subnets) {
    const li = document.createElement('li');
    const pct = subnet.usable ? Math.min(100, (subnet.used / subnet.usable) * 100) : 0;
    li.innerHTML = `
      <button data-subnet="${subnet.id}" class="${subnet.id === state.selectedId ? 'active' : ''}">
        <span class="row">
          <span class="name">${escapeHTML(subnet.name || subnet.cidr)}</span>
          <span class="cidr">${subnet.used}/${formatCount(subnet.usable)}</span>
        </span>
        <span class="cidr">${escapeHTML(subnet.cidr)}</span>
        <span class="bar"><span style="width:${pct.toFixed(1)}%"></span></span>
      </button>`;
    list.appendChild(li);
  }
}

function renderStats() {
  const s = state.stats || {};
  $('#stats').innerHTML = `
    <div class="stat"><span>Hosts</span><b>${formatCount(s.hosts || 0)}</b></div>
    <div class="stat"><span>Static</span><b>${formatCount(s.static || 0)}</b></div>
    <div class="stat"><span>Reserved</span><b>${formatCount(s.reserved || 0)}</b></div>
    <div class="stat"><span>DHCP leases</span><b>${formatCount(s.dhcp || 0)}</b></div>`;
}

function renderSubnetHeader(subnet) {
  $('#subnet-title').textContent = subnet.cidr;
  const meta = [];
  if (subnet.name) meta.push(`<span>${escapeHTML(subnet.name)}</span>`);
  if (subnet.vlan != null) meta.push(`<span>VLAN ${subnet.vlan}</span>`);
  if (subnet.gateway) meta.push(`<span>gateway ${escapeHTML(subnet.gateway)}</span>`);
  if (subnet.dhcp_start) meta.push(`<span>DHCP ${escapeHTML(subnet.dhcp_start)} - ${escapeHTML(subnet.dhcp_end)}</span>`);
  meta.push(`<span>${subnet.used} of ${formatCount(subnet.usable)} used</span>`);
  $('#subnet-meta').innerHTML = meta.join('');

  const extra = [];
  if (subnet.next_free && subnet.next_free.length) {
    extra.push(`next free ${subnet.next_free.map(escapeHTML).join(', ')}`);
  }
  if (subnet.description) extra.push(escapeHTML(subnet.description));
  $('#subnet-extra').innerHTML = extra.join(' &middot; ');
  $('#subnet-extra').hidden = extra.length === 0;
  $('#grid-note').textContent = '';
}

function renderLegend() {
  $('#legend').innerHTML = `
    <span><i style="background:var(--free);border:1px solid var(--border-strong)"></i>free</span>
    <span><i style="background:var(--static)"></i>static</span>
    <span><i style="background:var(--reserved)"></i>reserved</span>
    <span><i style="background:var(--dhcp)"></i>dhcp</span>
    <span><i style="background:#fff;box-shadow:0 0 0 2px var(--gateway)"></i>gateway</span>`;
}

const MAX_CELLS = 1024;

function renderGrid(subnet) {
  const grid = $('#grid');
  renderLegend();
  const range = subnet.cidr.includes(':') ? null : subnetRange(subnet.cidr);
  if (!range) {
    grid.innerHTML = '';
    $('#grid-note').textContent = 'The address map draws IPv4 subnets. This subnet is IPv6, so its hosts are in the table below.';
    return;
  }
  if (range.usable > MAX_CELLS) {
    grid.innerHTML = '';
    $('#grid-note').textContent =
      `${formatCount(range.usable)} usable addresses is too many to draw. ` +
      `Use the host table, the search box, or netledger free --subnet ${subnet.cidr}.`;
    return;
  }
  const byIP = new Map(hostsForSubnet(subnet.id).map((h) => [h.ip, h]));
  const gateway = subnet.gateway || '';
  const cells = [];
  for (let n = range.first; n <= range.last; n += 1) {
    const ip = intToIp(n);
    const host = byIP.get(ip);
    const classes = ['cell'];
    if (host) classes.push(host.state);
    else classes.push('free');
    if (ip === gateway) classes.push('gateway');
    const label = ip.split('.').pop();
    const title = host
      ? `${ip} - ${host.hostname || 'unnamed'} (${host.state})${host.mac ? ' ' + host.mac : ''}`
      : `${ip} - free`;
    cells.push(`<div class="${classes.join(' ')}" data-ip="${ip}" title="${escapeHTML(title)}">${label}</div>`);
  }
  grid.innerHTML = cells.join('');
  const used = hostsForSubnet(subnet.id).length;
  $('#grid-note').textContent = `${formatCount(range.usable)} usable addresses, ${used} recorded. Click a free cell to add a host, or a taken one to edit it.`;
}

function renderHostRows(hosts, withSubnet) {
  if (!hosts.length) {
    return `<tr><td class="empty" colspan="${withSubnet ? 8 : 8}">No hosts recorded here yet.</td></tr>`;
  }
  return hosts.map((h) => {
    const tags = (h.tags || []).map((t) => `<span class="tag">${escapeHTML(t)}</span>`).join('');
    return `<tr>
      <td class="ip">${escapeHTML(h.ip)}</td>
      <td>${h.hostname ? escapeHTML(h.hostname) : '<span class="muted">-</span>'}</td>
      <td class="mac">${h.mac ? escapeHTML(h.mac) : '<span class="muted">-</span>'}</td>
      <td><span class="badge ${h.state}">${h.state}</span></td>
      ${withSubnet ? `<td class="mac">${escapeHTML(h.subnet_cidr || '-')}</td>` : ''}
      <td>${tags || '<span class="muted">-</span>'}</td>
      <td>${h.owner ? escapeHTML(h.owner) : '<span class="muted">-</span>'}</td>
      ${withSubnet ? '' : `<td class="muted small">${h.last_seen ? timeAgo(h.last_seen) : '-'}</td>`}
      <td class="actions">
        <button class="icon-btn" data-edit="${h.id}" title="Edit ${escapeHTML(h.ip)}">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 20h4L19.5 8.5a2.1 2.1 0 0 0-3-3L5 17v3z"/><path d="M14.5 6.5l3 3"/></svg>
        </button>
        <button class="icon-btn danger" data-delete="${h.id}" title="Delete ${escapeHTML(h.ip)}">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 7h14M9.5 7V5h5v2M7.5 7l.9 12h7.2l.9-12"/></svg>
        </button>
      </td>
    </tr>`;
  }).join('');
}

function renderHostTable(subnet) {
  const hosts = hostsForSubnet(subnet.id);
  $('#host-count').textContent = hosts.length;
  $('#host-rows').innerHTML = renderHostRows(hosts, false);
}

function renderMatches() {
  const card = $('#matches-card');
  const q = state.query.trim();
  if (!q) {
    card.hidden = true;
    return;
  }
  const needle = q.toLowerCase();
  const matches = state.hosts.filter((h) => {
    const hay = [h.ip, h.mac, h.hostname, h.owner, h.note, (h.tags || []).join(' ')].join(' ').toLowerCase();
    return hay.includes(needle) || h.mac.replace(/:/g, '').includes(needle.replace(/:/g, ''));
  });
  card.hidden = false;
  $('#matches-count').textContent = matches.length;
  $('#match-rows').innerHTML = renderHostRows(matches, true);
}

/* -------------------------------- actions -------------------------------- */

function selectSubnet(id) {
  state.selectedId = id;
  try { localStorage.setItem('netledger.subnet', String(id)); } catch { /* private mode */ }
  render();
}

function openHostDialog(host, presetIP) {
  const form = $('#host-form');
  form.reset();
  $('#host-error').hidden = true;
  form.dataset.id = host ? host.id : '';
  $('#host-dialog-title').textContent = host ? 'Edit host' : 'Add host';
  if (host) {
    form.ip.value = host.ip;
    form.hostname.value = host.hostname || '';
    form.mac.value = host.mac || '';
    form.owner.value = host.owner || '';
    form.tags.value = (host.tags || []).join(', ');
    form.note.value = host.note || '';
    form.state.value = host.state;
  } else {
    form.ip.value = presetIP || '';
    form.state.value = 'static';
  }
  $('#host-dialog').showModal();
  form.ip.focus();
  form.ip.select();
}

function openSubnetDialog(subnet) {
  const form = $('#subnet-form');
  form.reset();
  $('#subnet-error').hidden = true;
  form.dataset.id = subnet ? subnet.id : '';
  $('#subnet-dialog-title').textContent = subnet ? 'Edit subnet' : 'Add subnet';
  if (subnet) {
    form.cidr.value = subnet.cidr;
    form.name.value = subnet.name || '';
    form.vlan.value = subnet.vlan == null ? '' : subnet.vlan;
    form.gateway.value = subnet.gateway || '';
    form.dhcp_start.value = subnet.dhcp_start || '';
    form.dhcp_end.value = subnet.dhcp_end || '';
    form.description.value = subnet.description || '';
  }
  $('#subnet-dialog').showModal();
  form.cidr.focus();
}

async function saveHost(event) {
  event.preventDefault();
  const form = event.target;
  const id = form.dataset.id;
  const payload = {
    ip: form.ip.value.trim(),
    mac: form.mac.value.trim(),
    hostname: form.hostname.value.trim(),
    owner: form.owner.value.trim(),
    note: form.note.value.trim(),
    tags: form.tags.value.split(',').map((t) => t.trim()).filter(Boolean),
    state: form.state.value,
  };
  const error = $('#host-error');
  error.hidden = true;
  try {
    if (id) {
      await api(`/api/hosts/${id}`, { method: 'PUT', body: JSON.stringify(payload) });
      toast('Host updated');
    } else {
      await api('/api/hosts', { method: 'POST', body: JSON.stringify(payload) });
      toast('Host added');
    }
    $('#host-dialog').close();
    await load();
  } catch (err) {
    error.textContent = err.message;
    error.hidden = false;
  }
}

async function saveSubnet(event) {
  event.preventDefault();
  const form = event.target;
  const id = form.dataset.id;
  const vlanText = form.vlan.value.trim();
  const payload = {
    cidr: form.cidr.value.trim(),
    name: form.name.value.trim(),
    vlan: vlanText === '' ? null : Number(vlanText),
    gateway: form.gateway.value.trim(),
    dhcp_start: form.dhcp_start.value.trim(),
    dhcp_end: form.dhcp_end.value.trim(),
    description: form.description.value.trim(),
  };
  const error = $('#subnet-error');
  error.hidden = true;
  try {
    if (id) {
      await api(`/api/subnets/${id}`, { method: 'PUT', body: JSON.stringify(payload) });
      toast('Subnet updated');
    } else {
      const created = await api('/api/subnets', { method: 'POST', body: JSON.stringify(payload) });
      state.selectedId = created.id;
      toast('Subnet added');
    }
    $('#subnet-dialog').close();
    await load();
  } catch (err) {
    error.textContent = err.message;
    error.hidden = false;
  }
}

async function deleteHost(id) {
  const host = state.hosts.find((h) => h.id === id);
  if (!host) return;
  if (!confirm(`Delete ${host.ip}${host.hostname ? ' (' + host.hostname + ')' : ''}?`)) return;
  try {
    await api(`/api/hosts/${id}`, { method: 'DELETE' });
    toast('Host deleted');
    await load();
  } catch (err) {
    toast(err.message, true);
  }
}

async function deleteSubnet() {
  const subnet = selectedSubnet();
  if (!subnet) return;
  if (!confirm(`Delete subnet ${subnet.cidr}?`)) return;
  try {
    await api(`/api/subnets/${subnet.id}`, { method: 'DELETE' });
    toast('Subnet deleted');
    state.selectedId = null;
    await load();
  } catch (err) {
    if (err.status === 409 && confirm(`${err.message}\n\nDelete the subnet and its hosts?`)) {
      try {
        await api(`/api/subnets/${subnet.id}?force=1`, { method: 'DELETE' });
        toast('Subnet and its hosts deleted');
        state.selectedId = null;
        await load();
      } catch (inner) {
        toast(inner.message, true);
      }
      return;
    }
    toast(err.message, true);
  }
}

async function copyNextFree() {
  const subnet = selectedSubnet();
  if (!subnet) return;
  let next = subnet.next_free && subnet.next_free[0];
  if (!next) {
    try {
      const res = await api(`/api/free?subnet=${encodeURIComponent(subnet.cidr)}&count=1`);
      next = res.next_free[0];
    } catch (err) {
      toast(err.message, true);
      return;
    }
  }
  if (!next) {
    toast('This subnet has no free addresses left', true);
    return;
  }
  try {
    await navigator.clipboard.writeText(next);
    toast(`${next} copied`);
  } catch {
    toast(`Next free address is ${next}`);
  }
}

function downloadExport(format) {
  const subnet = selectedSubnet();
  const params = new URLSearchParams({ format, download: '1' });
  if (subnet) params.set('subnet', subnet.cidr);
  window.location.href = '/api/export?' + params.toString();
}

/* ------------------------------- wiring ---------------------------------- */

function wire() {
  $('#search').addEventListener('input', (event) => {
    state.query = event.target.value;
    renderMatches();
  });

  document.addEventListener('keydown', (event) => {
    if (event.key === '/' && document.activeElement !== $('#search')) {
      const dialogOpen = $$('dialog').some((d) => d.open);
      if (!dialogOpen) {
        event.preventDefault();
        $('#search').focus();
      }
    }
  });

  $('#subnet-list').addEventListener('click', (event) => {
    const button = event.target.closest('button[data-subnet]');
    if (button) selectSubnet(Number(button.dataset.subnet));
  });

  $('#grid').addEventListener('click', (event) => {
    const cell = event.target.closest('.cell');
    if (!cell) return;
    const host = state.hosts.find((h) => h.ip === cell.dataset.ip);
    openHostDialog(host || null, cell.dataset.ip);
  });

  for (const tbody of [$('#host-rows'), $('#match-rows')]) {
    tbody.addEventListener('click', (event) => {
      const edit = event.target.closest('button[data-edit]');
      if (edit) {
        const host = state.hosts.find((h) => h.id === Number(edit.dataset.edit));
        if (host) openHostDialog(host);
        return;
      }
      const del = event.target.closest('button[data-delete]');
      if (del) deleteHost(Number(del.dataset.delete));
    });
  }

  $('#add-host').addEventListener('click', () => openHostDialog(null));
  $('#add-subnet').addEventListener('click', () => openSubnetDialog(null));
  $('#empty-add').addEventListener('click', () => openSubnetDialog(null));
  $('#edit-subnet').addEventListener('click', () => {
    const subnet = selectedSubnet();
    if (subnet) openSubnetDialog(subnet);
  });
  $('#delete-subnet').addEventListener('click', deleteSubnet);
  $('#copy-next').addEventListener('click', copyNextFree);

  $('#host-form').addEventListener('submit', saveHost);
  $('#subnet-form').addEventListener('submit', saveSubnet);
  $$('[data-close]').forEach((btn) => btn.addEventListener('click', () => btn.closest('dialog').close()));

  const menu = $('#export-menu');
  const toggle = $('#export-toggle');
  toggle.addEventListener('click', (event) => {
    event.stopPropagation();
    menu.hidden = !menu.hidden;
    toggle.setAttribute('aria-expanded', String(!menu.hidden));
  });
  menu.addEventListener('click', (event) => {
    const button = event.target.closest('button[data-format]');
    if (!button) return;
    menu.hidden = true;
    toggle.setAttribute('aria-expanded', 'false');
    downloadExport(button.dataset.format);
  });
  document.addEventListener('click', () => {
    if (!menu.hidden) {
      menu.hidden = true;
      toggle.setAttribute('aria-expanded', 'false');
    }
  });
}

async function load() {
  const data = await api('/api/state');
  state.subnets = data.subnets || [];
  state.hosts = data.hosts || [];
  state.stats = data.stats || {};
  state.version = data.version || '';
  // A ?subnet= link wins, then the last subnet the browser looked at.
  const wanted = new URLSearchParams(window.location.search).get('subnet');
  const linked = wanted
    ? state.subnets.find((s) => s.cidr === wanted || s.name === wanted || String(s.id) === wanted)
    : null;
  if (linked) {
    state.selectedId = linked.id;
  } else if (state.selectedId == null || !state.subnets.some((s) => s.id === state.selectedId)) {
    let stored = null;
    try { stored = Number(localStorage.getItem('netledger.subnet')); } catch { stored = null; }
    const match = state.subnets.find((s) => s.id === stored);
    state.selectedId = match ? match.id : (state.subnets[0] ? state.subnets[0].id : null);
  }
  render();
}

wire();
load().catch((err) => toast('Cannot load netledger: ' + err.message, true));
