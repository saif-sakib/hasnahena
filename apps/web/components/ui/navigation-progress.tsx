'use client';

import { Suspense, useEffect, useRef, useState } from 'react';
import { usePathname, useSearchParams } from 'next/navigation';
import { normalizeRouteUrl, shouldStartNavigation } from '@/lib/navigation-progress';

function NavigationProgressInner() {
  const pathname = usePathname() ?? '/';
  const searchParams = useSearchParams();
  const currentUrl = normalizeRouteUrl(pathname, searchParams?.toString() ?? '');

  const currentUrlRef = useRef(currentUrl);
  useEffect(() => {
    currentUrlRef.current = currentUrl;
  }, [currentUrl]);

  const [navFrom, setNavFrom] = useState<string | null>(null);
  const [progress, setProgress] = useState(0);

  const isPending = navFrom !== null && navFrom === currentUrl;
  const isCompleting = navFrom !== null && navFrom !== currentUrl;

  useEffect(() => {
    const handleClick = (event: MouseEvent) => {
      const target = event.target;
      const anchor = target instanceof Element ? target.closest('a[href]') : null;
      if (!(anchor instanceof HTMLAnchorElement)) return;

      const start = shouldStartNavigation({
        href: anchor.href,
        currentOrigin: window.location.origin,
        currentUrl: currentUrlRef.current,
        target: anchor.target,
        hasDownload: anchor.hasAttribute('download'),
        defaultPrevented: event.defaultPrevented,
        button: event.button,
        metaKey: event.metaKey,
        ctrlKey: event.ctrlKey,
        shiftKey: event.shiftKey,
        altKey: event.altKey,
      });
      if (!start) return;

      setNavFrom(currentUrlRef.current);
      setProgress(18);
    };

    const handlePopState = () => {
      setNavFrom(null);
      setProgress(0);
    };

    document.addEventListener('click', handleClick, true);
    window.addEventListener('popstate', handlePopState);
    return () => {
      document.removeEventListener('click', handleClick, true);
      window.removeEventListener('popstate', handlePopState);
    };
  }, []);

  useEffect(() => {
    if (!isPending) return;
    const interval = window.setInterval(() => {
      setProgress((prev) => {
        if (prev >= 88) return prev;
        const step = Math.max(2, (88 - prev) * 0.18);
        return Math.min(88, Math.round(prev + step));
      });
    }, 250);
    const timeout = window.setTimeout(() => {
      setNavFrom(null);
      setProgress(0);
    }, 12_000);
    return () => {
      window.clearInterval(interval);
      window.clearTimeout(timeout);
    };
  }, [isPending]);

  useEffect(() => {
    if (!isCompleting) return;
    const timeout = window.setTimeout(() => {
      setNavFrom(null);
      setProgress(0);
    }, 220);
    return () => window.clearTimeout(timeout);
  }, [isCompleting]);

  if (!isPending && !isCompleting) return null;

  return (
    <div
      aria-hidden="true"
      data-navigation-progress={isPending ? 'loading' : 'completing'}
      className="pointer-events-none fixed inset-x-0 top-0 z-[100] h-[3px] overflow-hidden bg-emerald-500/15"
    >
      <div
        className={`h-full bg-emerald-600 shadow-[0_0_8px_rgba(5,150,105,0.55)] transition-[width,opacity] ease-out motion-reduce:transition-none ${
          isCompleting ? 'duration-150 opacity-0' : 'duration-200 opacity-100'
        }`}
        style={{ width: `${isCompleting ? 100 : Math.max(progress, 15)}%` }}
      />
    </div>
  );
}

/**
 * Top viewport progress bar shown immediately on internal link clicks.
 * Suspense boundary keeps `useSearchParams()` from breaking static prerendering.
 */
export function NavigationProgress() {
  return (
    <Suspense fallback={null}>
      <NavigationProgressInner />
    </Suspense>
  );
}
