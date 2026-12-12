let accessToken = null;
let refreshPromise = null;

export function setAccessToken(token) {
  accessToken = token;
}

export function hasAccessToken() {
  return accessToken !== null;
}

export function refreshSession() {
  if (!refreshPromise) {
    refreshPromise = fetch('/api/auth/refresh', { method: 'POST', credentials: 'same-origin' })
      .then(async (res) => {
        if (!res.ok) {
          accessToken = null;
          return false;
        }
        const data = await res.json();
        accessToken = data.token;
        return true;
      })
      .catch(() => {
        accessToken = null;
        return false;
      })
      .finally(() => {
        refreshPromise = null;
      });
  }
  return refreshPromise;
}

async function request(path, options = {}) {
  const send = () =>
    fetch(path, {
      ...options,
      credentials: 'same-origin',
      headers: {
        ...(options.headers || {}),
        ...(accessToken ? { Authorization: `Bearer ${accessToken}` } : {}),
      },
    });

  let res = await send();
  if (res.status === 401 && path !== '/api/auth/refresh') {
    if (await refreshSession()) {
      res = await send();
    }
  }
  return res;
}

export async function apiFetch(path, options = {}) {
  const res = await request(path, options);
  if (!res.ok) {
    const err = new Error((await res.text()).trim() || res.statusText);
    err.status = res.status;
    throw err;
  }
  if (res.status === 204) return null;
  return res.json();
}

export async function login(email, password) {
  const res = await fetch('/api/users/login', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email, password }),
  });
  if (res.status === 429) throw new Error('Too many attempts, wait a moment and retry');
  if (!res.ok) throw new Error('Invalid email or password');
  const data = await res.json();
  accessToken = data.token;
  return data.user;
}

export async function logout() {
  try {
    await fetch('/api/auth/logout', { method: 'POST', credentials: 'same-origin' });
  } finally {
    accessToken = null;
  }
}

export function listFolders(parentId) {
  const query = parentId ? `?parent_id=${encodeURIComponent(parentId)}` : '';
  return apiFetch(`/api/folders${query}`);
}

export function listFiles(folderId) {
  const query = folderId ? `?folder_id=${encodeURIComponent(folderId)}` : '';
  return apiFetch(`/api/files${query}`);
}

export function createFolder(name, parentId) {
  return apiFetch('/api/folders', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name, parent_id: parentId || undefined }),
  });
}

export function uploadFile(file, folderId) {
  const form = new FormData();
  form.append('file', file);
  if (folderId) form.append('folder_id', folderId);
  return apiFetch('/api/files', { method: 'POST', body: form });
}

export function deleteFile(id) {
  return apiFetch(`/api/files/${id}`, { method: 'DELETE' });
}

export function deleteFolder(id) {
  return apiFetch(`/api/folders/${id}`, { method: 'DELETE' });
}

export async function downloadFile(id, name) {
  const res = await request(`/api/files/${id}/download`);
  if (!res.ok) throw new Error('Download failed');
  const url = URL.createObjectURL(await res.blob());
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}
export function listTrash() {
  return apiFetch('/api/trash');
}

export function restoreItem(type, id) {
  return apiFetch(`/api/${type === 'folder' ? 'folders' : 'files'}/${id}/restore`, { method: 'POST' });
}

export function purgeItem(type, id) {
  return apiFetch(`/api/trash/${type === 'folder' ? 'folders' : 'files'}/${id}`, { method: 'DELETE' });
}

export function emptyTrash() {
  return apiFetch('/api/trash', { method: 'DELETE' });
}