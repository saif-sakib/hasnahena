export default function AuthLoading() {
  return (
    <div
      role="status"
      aria-busy="true"
      className="flex min-h-[60vh] items-center justify-center"
    >
      <div className="h-9 w-9 animate-spin rounded-full border-4 border-emerald-600 border-t-transparent" />
    </div>
  );
}
