/**
 * Axios HTTP Client Configuration
 * Base client with interceptors for authentication, token refresh, and error handling
 */

import axios, { AxiosInstance, AxiosError, InternalAxiosRequestConfig, AxiosResponse } from 'axios'
import type { ApiResponse } from '@/types'
import { getLocale } from '@/i18n'
import {
  ADMIN_UI_REQUEST_HEADER,
  USER_UI_REQUEST_HEADER,
  shouldMarkAdminUIRequest,
  shouldMarkUserUIRequest,
} from './adminUIRequest'
import { readSession, removeSession, sessionCurrent, type SessionSnapshot } from './session'
import { isSigningOut, refreshAuthTokens } from './tokenRefresh'
import { getAPIBaseURL } from './url'
export { buildApiUrl, buildGatewayUrl } from './url'

// ==================== Axios Instance Configuration ====================

export const apiClient: AxiosInstance = axios.create({
  baseURL: getAPIBaseURL(),
  withCredentials: true,
  timeout: 30000,
  headers: {
    'Content-Type': 'application/json'
  }
})

// ==================== Request Interceptor ====================

// Get user's timezone
const getUserTimezone = (): string => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone
  } catch {
    return 'UTC'
  }
}

interface SessionRequest extends InternalAxiosRequestConfig {
  _retry?: boolean
  _session?: string
}

// Keep the original pair off Axios configs, headers and error serialization.
const sentSessions = new WeakMap<SessionRequest, SessionSnapshot>()

function markExpired() {
  try {
    sessionStorage.setItem('auth_expired', '1')
  } catch { /* A missing notice must not block the sign-in redirect. */ }
}

const sessionChangedError = () => ({
  status: 401,
  code: 'AUTH_SESSION_CHANGED',
  message: 'Authentication session changed during request.'
})

apiClient.interceptors.request.use(
  (config: SessionRequest) => {
    // Pin the first dispatch as well as retries, including requests started while anonymous.
    const session = readSession()
    if (!sessionCurrent(session) || (config._session !== undefined && config._session !== session.key)) {
      throw sessionChangedError()
    }
    config._session = session.key
    sentSessions.set(config, session)
    if (session.token) config.headers.Authorization = `Bearer ${session.token}`

    // Attach locale for backend translations
    if (config.headers) {
      config.headers['Accept-Language'] = getLocale()
    }

    // Attach timezone for all GET requests (backend may use it for default date ranges)
    if (config.method === 'get') {
      if (!config.params) {
        config.params = {}
      }
      config.params.timezone = getUserTimezone()
    }

    if (config.headers) {
      const requestURL = String(config.url || '')
      if (shouldMarkAdminUIRequest(requestURL)) {
        config.headers[ADMIN_UI_REQUEST_HEADER] = '1'
      }
      if (shouldMarkUserUIRequest(requestURL)) {
        config.headers[USER_UI_REQUEST_HEADER] = '1'
      }
    }

    return config
  },
  (error) => { throw error },
  // Capture the initiating tab before a login can finish in another microtask.
  { synchronous: true }
)

// ==================== Response Interceptor ====================

// Retry-After 只接受整数秒；跨域部署未暴露该头或为 HTTP-date 形式时返回 undefined。
const parseRetryAfterSeconds = (headers: unknown): number | undefined => {
  const raw = (headers as Record<string, unknown> | undefined)?.['retry-after']
  if (typeof raw !== 'string' || !/^\d+$/.test(raw.trim())) return undefined
  return Number(raw.trim())
}

apiClient.interceptors.response.use(
  (response: AxiosResponse) => {
    const key = (response.config as SessionRequest)?._session
    if (key !== undefined) {
      const current = readSession()
      if (!sessionCurrent(current) || key !== current.key) return Promise.reject(sessionChangedError())
    }
    // Unwrap standard API response format { code, message, data }
    const apiResponse = response.data as ApiResponse<unknown>
    if (apiResponse && typeof apiResponse === 'object' && 'code' in apiResponse) {
      if (apiResponse.code === 0) {
        // Success - return the data portion
        response.data = apiResponse.data
      } else {
        // API error
        const resp = apiResponse as unknown as Record<string, unknown>
        return Promise.reject({
          status: response.status,
          code: apiResponse.code,
          message: apiResponse.message || 'Unknown error',
          reason: resp.reason,
          metadata: resp.metadata,
        })
      }
    }
    return response
  },
  async (error: AxiosError<ApiResponse<unknown>>) => {
    // Request cancellation: keep the original axios cancellation error so callers can ignore it.
    // Otherwise we'd misclassify it as a generic "network error".
    if (error.code === 'AUTH_SESSION_CHANGED' || error.code === 'ERR_CANCELED' || axios.isCancel(error)) {
      return Promise.reject(error)
    }

    const originalRequest = error.config as SessionRequest

    // Handle common errors
    if (error.response) {
      const { status, data } = error.response
      const url = String(error.config?.url || '')

      // Validate `data` shape to avoid HTML error pages breaking our error handling.
      const apiData = (typeof data === 'object' && data !== null ? data : {}) as Record<string, any>

      // Ops monitoring disabled: treat as feature-flagged 404, and proactively redirect away
      // from ops pages to avoid broken UI states.
      if (status === 404 && apiData.message === 'Ops monitoring is disabled') {
        try {
          localStorage.setItem('ops_monitoring_enabled_cached', 'false')
        } catch {
          // ignore localStorage failures
        }
        try {
          window.dispatchEvent(new CustomEvent('ops-monitoring-disabled'))
        } catch {
          // ignore event failures
        }

        if (window.location.pathname.startsWith('/admin/ops')) {
          window.location.href = '/admin/settings'
        }

        return Promise.reject({
          status,
          code: 'OPS_DISABLED',
          message: apiData.message || error.message,
          url
        })
      }

      if (status === 423 && apiData.code === 'ADMIN_COMPLIANCE_ACK_REQUIRED') {
        try {
          window.dispatchEvent(new CustomEvent('admin-compliance-required', {
            detail: apiData.metadata || {}
          }))
        } catch {
          // ignore event failures
        }

        return Promise.reject({
          status,
          code: apiData.code,
          message: apiData.message || error.message,
          metadata: apiData.metadata,
        })
      }

      // 401: Try to refresh the token if we have a refresh token
      // This handles TOKEN_EXPIRED, INVALID_TOKEN, TOKEN_REVOKED, etc.
      // The upstream account can lose authorization while the admin session is valid.
      const quotaAuthFailure = apiData.reason === 'OPENAI_QUOTA_UPSTREAM_ERROR' ||
        apiData.reason === 'OPENAI_QUOTA_RESET_UPSTREAM_ERROR'
      if (status === 401 && !quotaAuthFailure && !originalRequest._retry) {
        // A late 401 must neither clear a different user's session nor retry as that user.
        const session = readSession()
        // Logout runs inside the refresh Web Lock and must never reacquire it.
        if (url === '/auth/logout' || isSigningOut(session.key)) return Promise.reject(sessionChangedError())
        if (!sessionCurrent(session) || (originalRequest._session !== undefined && originalRequest._session !== session.key)) {
          return Promise.reject(sessionChangedError())
        }
        const started = sentSessions.get(originalRequest) ?? session
        // The same JWT may be issued twice within one second. A late rejection
        // of the old pair does not authorize spending or removing the new RT.
        if (started.token === session.token && started.refreshToken !== session.refreshToken) {
          return Promise.reject(sessionChangedError())
        }
        const refreshToken = session.token && session.refreshToken
        const isAuthEndpoint =
          url.includes('/auth/login') || url.includes('/auth/register') || url.includes('/auth/refresh')

        // If we have a refresh token and this is not an auth endpoint, try to refresh
        if (refreshToken && !isAuthEndpoint) {
          originalRequest._retry = true

          try {
            const headers = originalRequest.headers as Record<string, unknown> | undefined
            const authHeader = headers?.Authorization ?? headers?.authorization
            const failedAccessToken =
              typeof authHeader === 'string' && authHeader.startsWith('Bearer ')
                ? authHeader.slice('Bearer '.length)
                : null
            const tokens = await refreshAuthTokens({ failedAccessToken })

            // Retry the original request with the refreshed token
            if (originalRequest.headers) {
              originalRequest.headers.Authorization = `Bearer ${tokens.access_token}`
            }
            return apiClient(originalRequest)
          } catch (refreshError) {
            // A stale request must never destroy a session that was logged out or replaced while
            // its refresh was in flight (for example, when another tab signs in as another user).
            const sessionChanged =
              isSigningOut(session.key) || localStorage.getItem('refresh_token') !== refreshToken ||
              readSession().key !== session.key || !sessionCurrent()
            if (sessionChanged) {
              return Promise.reject(sessionChangedError())
            }

            if (axios.isAxiosError(refreshError)) {
              const refreshStatus = refreshError.response?.status ?? 0
              if (refreshStatus === 0 || refreshStatus === 429 || refreshStatus >= 500) {
                return Promise.reject({
                  status: refreshStatus,
                  code: 'TOKEN_REFRESH_UNAVAILABLE',
                  message: refreshError.response?.data?.message || refreshError.message
                })
              }
            }

            // Clear tokens and redirect to login
            if (!removeSession(started)) return Promise.reject(sessionChangedError())
            markExpired()

            if (!window.location.pathname.includes('/login')) {
              window.location.href = '/login'
            }

            return Promise.reject({
              status: 401,
              code: 'TOKEN_REFRESH_FAILED',
              message: 'Session expired. Please log in again.'
            })
          }
        }

        // A failed login attempt must not sign out an existing session.
        const hasToken = !!localStorage.getItem('auth_token')
        const headers = error.config?.headers as Record<string, unknown> | undefined
        const authHeader = headers?.Authorization ?? headers?.authorization
        const sentAuth =
          typeof authHeader === 'string'
            ? authHeader.trim() !== ''
            : Array.isArray(authHeader)
              ? authHeader.length > 0
              : !!authHeader

        if (hasToken && !isAuthEndpoint) {
          if ((typeof authHeader === 'string' && authHeader.startsWith('Bearer ') &&
              authHeader.slice(7) !== session.token) || !removeSession(started)) {
            return Promise.reject(sessionChangedError())
          }
        }
        if ((hasToken || sentAuth) && !isAuthEndpoint) {
          markExpired()
        }
        // Only redirect if not already on login page
        if (!window.location.pathname.includes('/login')) {
          window.location.href = '/login'
        }
      }

      // Return structured error
      return Promise.reject({
        status,
        code: apiData.code,
        reason: apiData.reason,
        error: apiData.error,
        message: apiData.message || apiData.detail || error.message,
        metadata: apiData.metadata,
        retry_after_seconds: parseRetryAfterSeconds(error.response.headers),
      })
    }

    // Network error
    return Promise.reject({
      status: 0,
      code: error.code || 'ERR_NETWORK',
      message: 'Network error. Please check your connection.'
    })
  }
)

export default apiClient
