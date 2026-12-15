// MiMo WebUI - Main Application JavaScript

// Configure marked.js once globally
if (typeof marked !== 'undefined') {
    marked.setOptions({ breaks: true, gfm: true, silent: true });
}

// Unified logout helper (clears HttpOnly cookie via backend)
async function logout() {
    try {
        await fetch('/api/logout', { method: 'POST' });
    } catch (e) {
        console.error('logout:', e);
    }
    window.location.href = '/login';
}

// Fetch wrapper that redirects to /login on 401
async function apiFetch(url, options = {}) {
    const resp = await fetch(url, options);
    if (resp.status === 401) {
        window.location.href = '/login';
        return null;
    }
    return resp;
}

// OpenAI-compatible SSE stream parser — parses JSON from data: lines
function parseSSEStream(reader, callbacks) {
    const decoder = new TextDecoder();
    let buffer = '';

    return new Promise((resolve, reject) => {
        function processChunk({ done, value }) {
            if (done) {
                if (callbacks.onDone) callbacks.onDone();
                resolve();
                return;
            }
            buffer += decoder.decode(value, { stream: true });
            const lines = buffer.split('\n');
            buffer = lines.pop() || '';

            for (const line of lines) {
                if (!line.startsWith('data:')) continue;
                const data = line.startsWith('data: ') ? line.slice(6) : line.slice(5);
                if (data === '[DONE]') {
                    if (callbacks.onDone) callbacks.onDone();
                    resolve();
                    return;
                }
                try {
                    const chunk = JSON.parse(data);
                    const delta = chunk.choices?.[0]?.delta;
                    if (!delta) continue;
                    if (delta.reasoning_content && callbacks.onReasoning) {
                        callbacks.onReasoning(delta.reasoning_content);
                    }
                    if (delta.content && callbacks.onMessage) {
                        callbacks.onMessage(delta.content);
                    }
                } catch (e) {
                    // Skip unparseable lines
                }
            }

            reader.read().then(processChunk).catch(reject);
        }
        reader.read().then(processChunk).catch(reject);
    });
}

// ============================================================
// Mobile nav drawer + settings modal state
// ============================================================
function mobileNavApp() {
    return {
        navOpen: false,
        showSettings: false,
        settingsForm: { base_url: '', api_key: '', model_version: 'mimo-v2.5' },
        settingsSaving: false,
        settingsSaved: false,
        pwForm: { old_password: '', new_password: '', confirm_password: '' },
        pwSaving: false,
        pwError: '',
        pwSaved: false,

        toggleNav() { this.navOpen = !this.navOpen; },
        closeNav() { this.navOpen = false; },

        async loadSettings() {
            try {
                const resp = await apiFetch('/api/settings');
                if (!resp) return;
                if (resp.ok) {
                    const data = await resp.json();
                    this.settingsForm.base_url = data.base_url || '';
                    this.settingsForm.api_key = data.api_key || '';
                    this.settingsForm.model_version = data.model_version || 'mimo-v2.5';
                }
            } catch (e) { console.error('loadSettings:', e); }
        },
        async saveSettings() {
            this.settingsSaving = true;
            this.settingsSaved = false;
            try {
                const resp = await apiFetch('/api/settings', {
                    method: 'PUT',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(this.settingsForm)
                });
                if (!resp) return;
                if (resp.ok) {
                    this.settingsSaved = true;
                    setTimeout(() => { this.settingsSaved = false; this.showSettings = false; }, 1500);
                }
            } catch (e) { console.error('saveSettings:', e); }
            finally { this.settingsSaving = false; }
        },
        async changePassword() {
            this.pwError = '';
            this.pwSaved = false;
            if (!this.pwForm.old_password || !this.pwForm.new_password) {
                this.pwError = '请填写原密码和新密码';
                return;
            }
            if (this.pwForm.new_password.length < 6) {
                this.pwError = '新密码至少需要 6 位';
                return;
            }
            if (this.pwForm.new_password !== this.pwForm.confirm_password) {
                this.pwError = '两次输入的新密码不一致';
                return;
            }
            this.pwSaving = true;
            try {
                const resp = await apiFetch('/api/password', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify({
                        old_password: this.pwForm.old_password,
                        new_password: this.pwForm.new_password
                    })
                });
                if (!resp) return;
                if (resp.ok) {
                    this.pwSaved = true;
                    this.pwForm = { old_password: '', new_password: '', confirm_password: '' };
                    setTimeout(() => { this.pwSaved = false; }, 2000);
                } else {
                    const err = await resp.json().catch(() => ({}));
                    this.pwError = err.error || '修改密码失败';
                }
            } catch (e) {
                this.pwError = '请求失败: ' + e.message;
            } finally {
                this.pwSaving = false;
            }
        }
    };
}

// Global safe markdown renderer with XSS protection via DOMPurify
function renderMarkdownSafe(text) {
    if (!text) return '';
    try {
        const rawHtml = typeof marked !== 'undefined' ? marked.parse(text) : text;
        return typeof DOMPurify !== 'undefined' ? DOMPurify.sanitize(rawHtml) : rawHtml;
    } catch (e) {
        const escaped = text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
        return escaped.replace(/\n/g, '<br>');
    }
}

// ============================================================
// Highlight active nav link
// ============================================================
document.addEventListener('DOMContentLoaded', function() {
    const path = window.location.pathname;
    document.querySelectorAll('.nav-link').forEach(function(link) {
        const href = link.getAttribute('href');
        if (href && (path === href || path.startsWith(href + '/'))) {
            link.classList.add('active', 'bg-gray-700', 'text-white');
        }
    });
});

// ============================================================
// IndexedDB helper for persisting file blobs across page navigation
// ============================================================
const _DB_NAME = 'mimo-webui-files';
const _DB_STORE = 'files';

function _openFileDB() {
    return new Promise((resolve, reject) => {
        const req = indexedDB.open(_DB_NAME, 1);
        req.onupgradeneeded = () => req.result.createObjectStore(_DB_STORE);
        req.onsuccess = () => resolve(req.result);
        req.onerror = () => reject(req.error);
    });
}

async function saveFileToDB(key, file) {
    const db = await _openFileDB();
    return new Promise((resolve, reject) => {
        const tx = db.transaction(_DB_STORE, 'readwrite');
        tx.objectStore(_DB_STORE).put(file, key);
        tx.oncomplete = () => resolve();
        tx.onerror = () => reject(tx.error);
    });
}

async function loadFileFromDB(key) {
    const db = await _openFileDB();
    return new Promise((resolve, reject) => {
        const tx = db.transaction(_DB_STORE, 'readonly');
        const req = tx.objectStore(_DB_STORE).get(key);
        req.onsuccess = () => resolve(req.result || null);
        req.onerror = () => reject(req.error);
    });
}

async function removeFileFromDB(key) {
    const db = await _openFileDB();
    return new Promise((resolve, reject) => {
        const tx = db.transaction(_DB_STORE, 'readwrite');
        tx.objectStore(_DB_STORE).delete(key);
        tx.oncomplete = () => resolve();
        tx.onerror = () => reject(tx.error);
    });
}
