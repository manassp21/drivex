import { Navigate } from 'react-router-dom';
import { hasAccessToken } from '../api';

export default function ProtectedRoute({ children }) {
  return hasAccessToken() ? children : <Navigate to="/login" replace />;
}