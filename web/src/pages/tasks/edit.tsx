import { useParams } from "react-router-dom";
import { TaskForm } from "@/components/tasks/task-form";

export default function TasksEditPage() {
  const { taskId } = useParams<{ taskId: string }>();
  return <TaskForm mode="edit" taskId={taskId} />;
}
