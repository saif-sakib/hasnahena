export default function DashboardLoading() {
  return (
    <div
      role="status"
      aria-busy="true"
      className="flex min-h-[60vh] items-center justify-center"
    >
      <div className="h-10 w-10 animate-spin rounded-full border-4 border-emerald-600 border-t-transparent" />
    </div>
  );
}
