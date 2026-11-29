type ToastType = 'info' | 'warn' | 'error'
// A toast may carry one link, as a submission's result does to its page.
type ToastLink = { to: string, label: string }

export function useToast() {
  const toast = useState<{ message: string, type: ToastType, link?: ToastLink } | null>('toast', () => null)
  const showToast = (message: string, type: ToastType = 'info', link?: ToastLink) => { toast.value = { message, type, link } }
  const dismissToast = () => { toast.value = null }
  return { toast, showToast, dismissToast }
}
