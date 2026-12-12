import { useState, useEffect } from 'react';
import { useNavigate } from 'react-router-dom';
import { listTrash, restoreItem, purgeItem, emptyTrash, logout } from '../api';
import './Home.css';

function formatDate(iso) {
  if (!iso) return '';
  return new Date(iso).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
}

function daysLeft(iso) {
  const ms = new Date(iso).getTime() + 30 * 24 * 3600 * 1000 - Date.now();
  return Math.max(0, Math.ceil(ms / (24 * 3600 * 1000)));
}

function Trash() {
  const [items, setItems] = useState([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const navigate = useNavigate();

  useEffect(() => {
    load();
  }, []);

  async function load() {
    try {
      setItems((await listTrash()) || []);
      setError('');
    } catch (err) {
      if (err.status === 401) {
        navigate('/login');
        return;
      }
      setError(err.message || 'Failed to load trash');
    } finally {
      setLoading(false);
    }
  }

  async function run(action) {
    try {
      await action();
      load();
    } catch (err) {
      setError(err.message);
    }
  }

  function handlePurge(item) {
    if (!window.confirm(`Permanently delete "${item.name}"? This cannot be undone.`)) return;
    run(() => purgeItem(item.type, item.id));
  }

  function handleEmpty() {
    if (!window.confirm('Permanently delete everything in the trash? This cannot be undone.')) return;
    run(emptyTrash);
  }

  async function handleLogout() {
    await logout();
    navigate('/login');
  }

  return (
    <div className="dx-page">
      <header className="dx-topbar">
        <div className="dx-brand">
          <span className="dx-logo">D</span>
          DriveX
        </div>
        <div className="dx-actions">
          <button className="dx-btn dx-btn-ghost" onClick={() => navigate('/home')}>
            My Drive
          </button>
          <button className="dx-btn dx-btn-ghost" onClick={handleLogout}>
            Log out
          </button>
        </div>
      </header>

      <main className="dx-main">
        <div className="dx-toolbar">
          <h2 className="dx-section-title">Trash</h2>
          {items.length > 0 && (
            <button className="dx-btn dx-btn-secondary" onClick={handleEmpty}>
              Empty trash
            </button>
          )}
        </div>
        <p className="dx-muted">Items in the trash are deleted forever after 30 days.</p>

        {error && (
          <div className="dx-error" role="alert">
            <span>{error}</span>
            <button onClick={() => setError('')} aria-label="Dismiss error">
              ×
            </button>
          </div>
        )}

        {loading && <p className="dx-muted">Loading…</p>}

        {!loading && items.length === 0 && (
          <div className="dx-empty">
            <h2>Trash is empty</h2>
            <p>Deleted files and folders show up here.</p>
          </div>
        )}

        <div className="dx-grid dx-grid-files">
          {items.map((item) => (
            <article className="dx-file" key={`${item.type}-${item.id}`}>
              <div className="dx-file-body">
                <div className="dx-name" title={item.name}>
                  {item.type === 'folder' ? '📁 ' : ''}
                  {item.name}
                </div>
                <div className="dx-meta">
                  <span>Deleted {formatDate(item.deleted_at)}</span>
                  <span>{daysLeft(item.deleted_at)} days left</span>
                </div>
              </div>
              <div className="dx-file-actions">
                <button
                  className="dx-btn dx-btn-small"
                  onClick={() => run(() => restoreItem(item.type, item.id))}
                >
                  Restore
                </button>
                <button
                  className="dx-btn dx-btn-small dx-danger"
                  onClick={() => handlePurge(item)}
                >
                  Delete forever
                </button>
              </div>
            </article>
          ))}
        </div>
      </main>
    </div>
  );
}

export default Trash;