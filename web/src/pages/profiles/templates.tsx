export default function ProfilesTemplatesPage() {
  return (
    <div className="mx-auto flex w-full max-w-7xl flex-col gap-6 p-4 md:p-6">
      <div className="grid auto-rows-min gap-4 md:grid-cols-3">
        <div className="bg-muted/50 flex aspect-video items-center justify-center rounded-xl text-sm text-muted-foreground">
          Profile Templates Content
        </div>
        <div className="bg-muted/50 aspect-video rounded-xl" />
        <div className="bg-muted/50 aspect-video rounded-xl" />
      </div>
      <div className="bg-muted/50 flex min-h-[100vh] items-center justify-center rounded-xl">
        <p className="text-muted-foreground text-xl">Profile Templates Page</p>
      </div>
    </div>
  );
}
