package kube

import (
	"context"
	"fmt"
	"slices"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// cronJob explains why a CronJob starts no Jobs, or why its latest ones fail.
func (g *diagnoser) cronJob(ctx context.Context, cj *batchv1.CronJob) error {
	suspended := cj.Spec.Suspend != nil && *cj.Spec.Suspend
	if suspended {
		g.add(finding("cronjob-suspended", "info", "The CronJob is suspended", "spec.suspend is true: it starts no Jobs",
			"Resume it to have it run on its schedule again.", nil))
	}
	evs, err := g.events(ctx, cj.Namespace, string(cj.UID))
	if err != nil {
		g.unread("events", err)
	}
	// what was wrong before it last started a Job is over
	if last := cj.Status.LastScheduleTime; last != nil {
		evs = slices.DeleteFunc(evs, func(e corev1.Event) bool { return lastSeen(e).Before(last.Time) })
	}
	if m := eventsWith(evs, "UnparseableSchedule", "UnParseableCronJobSchedule", "InvalidSchedule", "UnknownTimeZone"); len(m) > 0 {
		g.add(finding("cronjob-schedule", "error", "Its schedule cannot be used", "schedule "+cj.Spec.Schedule,
			"Fix spec.schedule or spec.timeZone.", nil, limit(m, 2)...))
	}
	if m := eventsWith(evs, "FailedCreate"); len(m) > 0 {
		g.add(finding("cronjob-create-failed", "error", "Its Jobs cannot be created", "schedule "+cj.Spec.Schedule,
			"A quota, an admission webhook or a policy refuses them; the message says which.", nil, limit(m, 2)...))
	}
	if m := eventsWith(evs, "MissSchedule", "TooManyMissedTimes"); len(m) > 0 && !suspended {
		g.add(finding("cronjob-missed", "warning", "It missed its schedule", "schedule "+cj.Spec.Schedule,
			"The controller was down or slow, or spec.startingDeadlineSeconds is too short.", nil, limit(m, 2)...))
	}

	l, err := g.kc.BatchV1().Jobs(cj.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list jobs: %w", err)
	}
	jobs := slices.DeleteFunc(l.Items, func(j batchv1.Job) bool { return !ownedByUID(j.OwnerReferences, string(cj.UID)) })
	slices.SortFunc(jobs, func(a, b batchv1.Job) int { return b.CreationTimestamp.Compare(a.CreationTimestamp.Time) })
	if len(jobs) == 0 && cj.Status.LastScheduleTime == nil && !suspended {
		g.add(finding("cronjob-not-run", "info", "It has not run yet", "schedule "+cj.Spec.Schedule, "", nil))
	}
	// the newest Jobs that still run and the last one that ended
	running := 0
	for i := range jobs {
		j := &jobs[i]
		if !jobEnded(j) {
			if running++; running > maxDiagnosedPods {
				continue
			}
		}
		if _, err := g.pods(ctx, cj.Namespace, selectorString(j.Spec.Selector), string(j.UID)); err != nil {
			return err
		}
		if f, ok := jobFailed(j); ok {
			f.Code, f.Title, f.Params["name"] = "cronjob-job-failed", "Its last Job "+j.Name+" failed", j.Name
			g.add(f)
			break
		}
		if jobEnded(j) {
			break
		}
		g.failedCreate(ctx, cj.Namespace, string(j.UID))
		if cj.Spec.ConcurrencyPolicy != batchv1.ForbidConcurrent {
			continue
		}
		params := map[string]string{"name": j.Name, "age": age(g.o.Now, j.CreationTimestamp.Time)}
		if m := eventsWith(evs, "JobAlreadyActive"); len(m) > 0 {
			g.add(finding("cronjob-blocked", "warning", "Job "+j.Name+" still runs, so no new ones start", "it started "+params["age"]+" ago; concurrencyPolicy is Forbid",
				"Find out why the Job does not end; spec.jobTemplate.spec.activeDeadlineSeconds stops one that hangs.", params, limit(m, 1)...))
		} else {
			g.add(finding("cronjob-running", "info", "Job "+j.Name+" is running", "it started "+params["age"]+" ago; concurrencyPolicy is Forbid, so no new ones start until it ends", "", params))
		}
	}
	return nil
}

func jobEnded(j *batchv1.Job) bool {
	return slices.ContainsFunc(j.Status.Conditions, func(c batchv1.JobCondition) bool {
		return (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) && c.Status == corev1.ConditionTrue
	})
}
