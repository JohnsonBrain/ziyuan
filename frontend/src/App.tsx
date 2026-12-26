import React, { useEffect, useState, useRef, useLayoutEffect, Suspense, lazy } from 'react';
import { Navbar, NavTab } from './components/Navbar';
import { SearchPage } from './pages/SearchPage';
import { ToastProvider, useToast } from './components/Toast';
import { AuthProvider, useAuth } from './context/AuthContext';
import { AuthModal } from './components/AuthModal';
import { useDownloadActivity } from './hooks/useDownloadActivity';
import { WifiOff } from 'lucide-react';

// Route-level code splitting: DownloadsPage and AdminPage are loaded asynchronously on demand
const DownloadsPage = lazy(() =>
  import('./pages/DownloadsPage').then((m) => ({ default: m.DownloadsPage }))
);
const AdminPage = lazy(() =>
  import('./pages/AdminPage').then((m) => ({ default: m.AdminPage }))
);

const PageLoadingSkeleton: React.FC = () => (
  <div className="py-24 flex flex-col items-center justify-center space-y-3.5">
    <div className="h-8 w-8 rounded-full border-2 border-indigo-500 border-t-transparent animate-spin" />
    <span className="text-xs text-slate-400">页面组件加载中...</span>
  </div>
);

export const AppContent: React.FC = () => {
  const [activeTab, setActiveTab] = useState<NavTab>(() => {
    try {
      const saved = sessionStorage.getItem('zy_active_tab') as NavTab;
      if (saved && (saved === 'search' || saved === 'downloads' || saved === 'admin')) {
        return saved;
      }
    } catch (_) {}
    return 'search';
  });
  const [visitedTabs, setVisitedTabs] = useState<Set<NavTab>>(() => new Set([activeTab]));
  const [isOffline, setIsOffline] = useState(() => typeof navigator !== 'undefined' && !navigator.onLine);
  const { user, isAdmin, loading: authLoading } = useAuth();
  const { error: toastError, success: toastSuccess } = useToast();
  // handleTabChange is invoked from long-lived callbacks (desktop notification clicks,
  // SSE subscription) captured on mount. Reading the tab from a ref keeps those calls
  // correct instead of comparing against the tab that was active at mount time.
  const activeTabRef = useRef<NavTab>(activeTab);
  activeTabRef.current = activeTab;

  const scrollPositions = useRef<Record<NavTab, number>>({
    search: 0,
    downloads: 0,
    admin: 0,
  });

  // Track window scroll continuously for the active tab
  useEffect(() => {
    const handleScroll = () => {
      scrollPositions.current[activeTab] = window.scrollY;
      try {
        sessionStorage.setItem(`zy_scroll_${activeTab}`, String(window.scrollY));
      } catch (_) {}
    };
    window.addEventListener('scroll', handleScroll, { passive: true });
    return () => window.removeEventListener('scroll', handleScroll);
  }, [activeTab]);

  // Load initial scroll from sessionStorage if available
  useEffect(() => {
    try {
      (['search', 'downloads', 'admin'] as NavTab[]).forEach((tab) => {
        const saved = sessionStorage.getItem(`zy_scroll_${tab}`);
        if (saved) {
          scrollPositions.current[tab] = Number(saved) || 0;
        }
      });
      const currentScroll = scrollPositions.current[activeTabRef.current] || 0;
      if (currentScroll > 0) {
        requestAnimationFrame(() => {
          window.scrollTo({ top: currentScroll, behavior: 'instant' as ScrollBehavior });
        });
      }
    } catch (_) {}
  }, []);

  const handleTabChange = (newTab: NavTab) => {
    const currentTab = activeTabRef.current;
    if (newTab === currentTab) {
      // Re-clicking current tab scrolls smoothly to top
      window.scrollTo({ top: 0, behavior: 'smooth' });
      scrollPositions.current[currentTab] = 0;
      try {
        sessionStorage.setItem(`zy_scroll_${currentTab}`, '0');
      } catch (_) {}
      return;
    }

    // Save current tab's scroll position before switching
    scrollPositions.current[currentTab] = window.scrollY;
    try {
      sessionStorage.setItem(`zy_scroll_${currentTab}`, String(window.scrollY));
      sessionStorage.setItem('zy_active_tab', newTab);
    } catch (_) {}

    activeTabRef.current = newTab;
    setActiveTab(newTab);
  };

  // Restore scroll position after activeTab changes
  useLayoutEffect(() => {
    const targetY = scrollPositions.current[activeTab] || 0;
    window.scrollTo({ top: targetY, behavior: 'instant' as ScrollBehavior });

    // Double check with next animation frames in case DOM height finishes rendering
    const raf1 = requestAnimationFrame(() => {
      window.scrollTo({ top: targetY, behavior: 'instant' as ScrollBehavior });
      requestAnimationFrame(() => {
        window.scrollTo({ top: targetY, behavior: 'instant' as ScrollBehavior });
      });
    });

    return () => cancelAnimationFrame(raf1);
  }, [activeTab]);

  const activity = useDownloadActivity(user?.id, () => handleTabChange('downloads'));

  // If user logs out while on admin tab, switch to search. Wait until the session has
  // been verified: right after a reload "user" is still empty, so acting on !isAdmin
  // bounced a real administrator off the admin tab before /auth/me answered.
  useEffect(() => {
    if (authLoading) return;
    if (activeTab === 'admin' && !isAdmin) {
      handleTabChange('search');
    }
  }, [isAdmin, activeTab, authLoading]);

  // Keep track of visited tabs to trigger lazy chunk loading on demand
  useEffect(() => {
    setVisitedTabs((prev) => {
      if (prev.has(activeTab)) return prev;
      const next = new Set(prev);
      next.add(activeTab);
      return next;
    });
  }, [activeTab]);

  // Network online/offline detection
  useEffect(() => {
    const handleOnline = () => {
      setIsOffline(false);
      toastSuccess('网络连接已恢复正常');
    };
    const handleOffline = () => {
      setIsOffline(true);
      toastError('网络连接已断开，请检查网络设置');
    };

    window.addEventListener('online', handleOnline);
    window.addEventListener('offline', handleOffline);
    return () => {
      window.removeEventListener('online', handleOnline);
      window.removeEventListener('offline', handleOffline);
    };
  }, [toastError, toastSuccess]);

  return (
    <div className="min-h-screen flex flex-col bg-slate-950 text-slate-100">
      {/* Offline Alert Bar */}
      {isOffline && (
        <div className="bg-rose-500/90 text-white text-xs py-1.5 px-4 text-center font-medium flex items-center justify-center space-x-2 sticky top-0 z-50 backdrop-blur-sm">
          <WifiOff className="h-3.5 w-3.5 animate-pulse" />
          <span>您当前处于离线状态，部分实时采集和下载功能可能受限</span>
        </div>
      )}

      <Navbar
        activeTab={activeTab}
        setActiveTab={handleTabChange}
        activeDownloadCount={activity.count}
      />

      <main className="flex-1 max-w-7xl w-full mx-auto px-4 sm:px-6 lg:px-8 py-8">
        <Suspense fallback={<PageLoadingSkeleton />}>
          <div style={{ display: activeTab === 'search' ? 'block' : 'none' }}>
            <SearchPage downloadTasks={activity.tasks} onGoToDownloads={() => handleTabChange('downloads')} />
          </div>
          {visitedTabs.has('downloads') && (
            <div style={{ display: activeTab === 'downloads' ? 'block' : 'none' }}>
              <DownloadsPage key={user?.id} />
            </div>
          )}
          {isAdmin && visitedTabs.has('admin') && (
            <div style={{ display: activeTab === 'admin' ? 'block' : 'none' }}>
              <AdminPage key={user?.id} />
            </div>
          )}
        </Suspense>
      </main>

      <footer className="border-t border-slate-900 bg-slate-950/80 py-6 text-center text-xs text-slate-500">
        <p>聚合影视资源采集与流媒体并发下载系统 · Gin + React + TypeScript + Vite</p>
      </footer>

      {/* Global Auth Modal */}
      <AuthModal />
    </div>
  );
};

import { ErrorBoundary } from './components/ErrorBoundary';

export const App: React.FC = () => {
  return (
    <ErrorBoundary>
      <ToastProvider>
        <AuthProvider>
          <AppContent />
        </AuthProvider>
      </ToastProvider>
    </ErrorBoundary>
  );
};

export default App;
