import { useLayoutEffect, useState } from 'react';
import { fitMenuToViewport } from '@/utils/fitMenuToViewport';

/**
 * A ref for a dropdown that keeps it on screen while it is open: fitted when
 * it opens, and again if the screen turns or resizes.
 */
export function useFitMenuToViewport(): (el: HTMLElement | null) => void {
  const [menu, setMenu] = useState<HTMLElement | null>(null);

  useLayoutEffect(() => {
    if (!menu) return;
    fitMenuToViewport(menu);
    const refit = () => fitMenuToViewport(menu);
    window.addEventListener('resize', refit);
    return () => window.removeEventListener('resize', refit);
  }, [menu]);

  return setMenu;
}
