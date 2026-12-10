import { useEffect, useState } from 'react';
import { Navigate, Outlet } from 'react-router-dom';
import { hasAccessToken, refreshSession } from '../api';

export default function ProtectedRoute({ children }) {
  const [status, setStatus] = useState(hasAccessToken() ? 'ok' : 'checking');

  useEffect(() => {
    if (status !== 'checking') return;
    let alive = true;
    refreshSession().then((ok) => {
      if (alive) setStatus(ok ? 'ok' : 'denied');
    });
    return () => {
      alive = false;
    };
  }, [status]);

  if (status === 'checking') return null;
  if (status === 'denied') return <Navigate to="/login" replace />;
  return children ?? <Outlet />;
}