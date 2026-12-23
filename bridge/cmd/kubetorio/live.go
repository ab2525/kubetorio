package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ab2525/kubetorio/bridge/internal/floor"
	"github.com/ab2525/kubetorio/bridge/internal/kube"
	"github.com/ab2525/kubetorio/bridge/internal/layout"
	"github.com/ab2525/kubetorio/bridge/internal/model"
	"github.com/ab2525/kubetorio/bridge/internal/oracle"
	"github.com/ab2525/kubetorio/bridge/internal/poller"
	"github.com/ab2525/kubetorio/bridge/internal/protocol"
	"github.com/ab2525/kubetorio/bridge/internal/rcon"
	"github.com/ab2525/kubetorio/bridge/internal/world"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/tools/cache"
)

type liveOptions struct {
	configPath     string
	layoutStore    string
	surfaceLabel   string
	statusDebounce time.Duration
	pollInterval   time.Duration
}

// runLive wires informers -> model -> layout -> render -> world -> RCON for
// the one M2 observe-mode context.
func runLive(ctx context.Context, client *rcon.Client, hello protocol.Hello, opts liveOptions, stdout io.Writer) error {
	contextConfig, err := kube.LoadContext(opts.configPath)
	if err != nil {
		return err
	}
	if contextConfig.EffectiveMode() != kube.ModeObserve {
		return fmt.Errorf("run: context %q mode %s is not supported; M2 supports observe only", contextConfig.Name, contextConfig.EffectiveMode())
	}
	contextName := strings.TrimSpace(contextConfig.Name)
	if contextName == "" {
		return fmt.Errorf("run: context name is required")
	}
	if contextName == floor.Ctx {
		return fmt.Errorf("run: context name %q is reserved for the factory floor", contextName)
	}

	kubeClient, err := contextConfig.NewClient()
	if err != nil {
		return err
	}
	set := kube.NewSet(kubeClient)
	trigger := make(chan struct{}, 1)
	notify := func() {
		select {
		case trigger <- struct{}{}:
		default:
		}
	}
	registerInformerNotifications(set, notify)

	executor := &lockedExecutor{client: client}
	storePath := opts.layoutStore
	if storePath == "" {
		storePath = defaultLayoutStorePath()
	}
	engine, store, err := openLayoutEngine(ctx, executor, contextName, storePath)
	if err != nil {
		return err
	}
	if store != nil {
		defer store.Close()
	}

	label := opts.surfaceLabel
	if strings.TrimSpace(label) == "" {
		label = contextName
	}
	reconciler := world.New(world.WithStatusDebounce(opts.statusDebounce))
	reconciler.SetGeneration(contextName, hello.Generations[contextName])
	projector := world.NewProjector(contextName, label, engine)

	set.Start(ctx)
	if err := set.WaitForCacheSync(ctx); err != nil {
		return err
	}

	lastLayout := engine.Export()
	layoutDirty := true
	saveLayout := func() error {
		if store == nil {
			return nil
		}
		state := engine.Export()
		if !layoutDirty && reflect.DeepEqual(state, lastLayout) {
			return nil
		}
		if err := store.Save(contextName, state); err != nil {
			return err
		}
		lastLayout = state
		layoutDirty = false
		return nil
	}
	if err := saveLayout(); err != nil {
		return err
	}

	reconnect := func() error {
		executor.mu.Lock()
		defer executor.mu.Unlock()
		if err := client.Reconnect(ctx); err != nil {
			return err
		}
		fresh, _, err := fetchHello(client)
		if err != nil {
			return err
		}
		if err := fresh.CheckCompatible(); err != nil {
			return err
		}
		reconciler.SetGeneration(contextName, fresh.Generations[contextName])
		reconciler.RequestResync(contextName)
		fmt.Fprintf(stdout, "RCON reconnected; scheduling full resync\n")
		notify()
		return nil
	}

	reconcile := func() error {
		input, err := informerModelInput(set)
		if err != nil {
			return err
		}
		order := firstSeenObjects(set.FirstSeen.Ordered())
		desired, err := projector.Project(input, order)
		if err != nil {
			return err
		}
		// Persist assignments before drawing them, so a crash between the
		// two cannot make the next process choose different slots.
		if err := saveLayout(); err != nil {
			return err
		}
		plan, err := reconciler.Plan(desired)
		if err != nil {
			return err
		}
		if plan.Empty() {
			return nil
		}
		result, err := reconciler.Apply(ctx, executor, plan)
		if len(result.Errors) > 0 {
			return fmt.Errorf("apply: %s", formatApplyErrors(result.Errors))
		}
		if err != nil {
			if reconnectErr := reconnect(); reconnectErr != nil {
				return fmt.Errorf("apply: %v (reconnect: %w)", err, reconnectErr)
			}
			return err
		}
		return nil
	}

	pollInterval := opts.pollInterval
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}
	eventPoller := &poller.Poller{Client: executor, Interval: pollInterval}
	pollTicker := time.NewTicker(pollInterval)
	defer pollTicker.Stop()

	var (
		debounceTimer *time.Timer
		debounceC     <-chan time.Time
		retryTimer    *time.Timer
		retryC        <-chan time.Time
		retryPending  bool
	)
	scheduleRetry := func() {
		stopTimer(&debounceTimer, &debounceC)
		resetTimer(&retryTimer, &retryC, retryInterval)
		retryPending = true
	}
	finishReconcile := func() {
		retryPending = false
		stopTimer(&retryTimer, &retryC)
	}
	doReconcile := func() {
		if err := reconcile(); err != nil {
			fmt.Fprintf(stdout, "reconcile: %v\n", err)
			scheduleRetry()
			return
		}
		finishReconcile()
	}
	refreshDebounce := func() {
		if retryPending {
			stopTimer(&debounceTimer, &debounceC)
			return
		}
		deadline, ok := reconciler.NextStatusDeadline(contextName)
		if !ok {
			stopTimer(&debounceTimer, &debounceC)
			return
		}
		delay := time.Until(deadline)
		if delay < 0 {
			delay = 0
		}
		resetTimer(&debounceTimer, &debounceC, delay)
	}

	fmt.Fprintf(stdout, "observing context %s; polling %s every %s\n", contextName, poller.PollCommand, pollInterval)
	notify()
	for {
		select {
		case <-ctx.Done():
			if err := saveLayout(); err != nil {
				fmt.Fprintf(stdout, "save layout: %v\n", err)
			}
			return nil
		case <-trigger:
			if retryPending {
				continue
			}
			doReconcile()
		case <-debounceC:
			if retryPending {
				continue
			}
			doReconcile()
		case <-retryC:
			retryC = nil
			retryPending = false
			doReconcile()
		case <-pollTicker.C:
			events, err := eventPoller.PollOnce()
			if err != nil {
				fmt.Fprintf(stdout, "poll: %v\n", err)
				if reconnectErr := reconnect(); reconnectErr != nil {
					return reconnectErr
				}
			}
			for _, event := range events {
				printEvent(stdout, event)
			}
		}
		refreshDebounce()
	}
}

func registerInformerNotifications(set *kube.Set, notify func()) {
	handler := cache.ResourceEventHandlerFuncs{
		AddFunc:    func(interface{}) { notify() },
		UpdateFunc: func(_, _ interface{}) { notify() },
		DeleteFunc: func(interface{}) { notify() },
	}
	informers := []cache.SharedIndexInformer{
		set.Namespaces.Informer(),
		set.Nodes.Informer(),
		set.Pods.Informer(),
		set.Deployments.Informer(),
		set.ReplicaSets.Informer(),
		set.StatefulSets.Informer(),
		set.DaemonSets.Informer(),
		set.Jobs.Informer(),
		set.CronJobs.Informer(),
	}
	for _, informer := range informers {
		_, _ = informer.AddEventHandler(handler)
	}
}

func informerModelInput(set *kube.Set) (model.Input, error) {
	namespaces, err := set.Namespaces.Lister().List(labels.Everything())
	if err != nil {
		return model.Input{}, err
	}
	nodes, err := set.Nodes.Lister().List(labels.Everything())
	if err != nil {
		return model.Input{}, err
	}
	pods, err := set.Pods.Lister().List(labels.Everything())
	if err != nil {
		return model.Input{}, err
	}
	deployments, err := set.Deployments.Lister().List(labels.Everything())
	if err != nil {
		return model.Input{}, err
	}
	replicaSets, err := set.ReplicaSets.Lister().List(labels.Everything())
	if err != nil {
		return model.Input{}, err
	}
	statefulSets, err := set.StatefulSets.Lister().List(labels.Everything())
	if err != nil {
		return model.Input{}, err
	}
	daemonSets, err := set.DaemonSets.Lister().List(labels.Everything())
	if err != nil {
		return model.Input{}, err
	}
	jobs, err := set.Jobs.Lister().List(labels.Everything())
	if err != nil {
		return model.Input{}, err
	}
	cronJobs, err := set.CronJobs.Lister().List(labels.Everything())
	if err != nil {
		return model.Input{}, err
	}
	return model.Input{
		Namespaces:   namespaces,
		Nodes:        nodes,
		Pods:         pods,
		Deployments:  deployments,
		ReplicaSets:  replicaSets,
		StatefulSets: statefulSets,
		DaemonSets:   daemonSets,
		Jobs:         jobs,
		CronJobs:     cronJobs,
	}, nil
}

func firstSeenObjects(seen []kube.Seen) []world.FirstSeenObject {
	out := make([]world.FirstSeenObject, 0, len(seen))
	for _, entry := range seen {
		out = append(out, world.FirstSeenObject{
			Kind:      entry.Kind,
			Namespace: entry.Namespace,
			Name:      entry.Name,
			UID:       string(entry.UID),
		})
	}
	return out
}

func openLayoutEngine(ctx context.Context, executor world.Executor, contextName, storePath string) (*layout.Engine, *layout.Store, error) {
	var store *layout.Store
	if storePath != "" {
		opened, err := layout.OpenStore(storePath)
		if err != nil {
			return nil, nil, err
		}
		store = opened
		engine, found, err := layout.Load(store, contextName, layout.DefaultConfig())
		if err != nil && !errors.Is(err, layout.ErrConfigMismatch) {
			_ = store.Close()
			return nil, nil, err
		}
		if err == nil && found {
			return engine, store, nil
		}
	}

	snapshot, err := fetchOracleSnapshot(ctx, executor, contextName)
	if err != nil {
		if store != nil {
			_ = store.Close()
		}
		return nil, nil, err
	}
	if len(snapshot.Zones) == 0 && len(snapshot.Entities) == 0 {
		engine, err := layout.New(layout.DefaultConfig())
		return engine, store, err
	}
	engine, err := layout.RebuildFromDump(snapshot, layout.DefaultConfig())
	if err != nil {
		if store != nil {
			_ = store.Close()
		}
		return nil, nil, err
	}
	return engine, store, nil
}

func fetchOracleSnapshot(ctx context.Context, executor world.Executor, contextName string) (oracle.Snapshot, error) {
	var pages []oracle.Dump
	cursor := ""
	for page := 0; page < 10000; page++ {
		if err := ctx.Err(); err != nil {
			return oracle.Snapshot{}, err
		}
		command := "/kt-dump " + contextName
		if cursor != "" {
			command += " " + cursor
		}
		raw, err := executor.Execute(command)
		if err != nil {
			return oracle.Snapshot{}, err
		}
		dump, err := oracle.Parse(raw)
		if err != nil {
			return oracle.Snapshot{}, err
		}
		pages = append(pages, dump)
		if dump.Done {
			return oracle.Merge(pages)
		}
		if dump.NextCursor == nil {
			return oracle.Snapshot{}, fmt.Errorf("world: /kt-dump page %d has no next cursor", dump.Cursor)
		}
		cursor = strconv.Itoa(*dump.NextCursor)
	}
	return oracle.Snapshot{}, fmt.Errorf("world: /kt-dump exceeded 10000 pages")
}

func defaultLayoutStorePath() string {
	if dir, err := os.UserConfigDir(); err == nil {
		return filepath.Join(dir, "kubetorio", "layout.db")
	}
	return "kubetorio-layout.db"
}

func formatApplyErrors(errs []protocol.ApplyError) string {
	parts := make([]string, 0, len(errs))
	for _, applyErr := range errs {
		parts = append(parts, fmt.Sprintf("op %d: %s", applyErr.Op, applyErr.Message))
	}
	return strings.Join(parts, "; ")
}

func resetTimer(timer **time.Timer, ch *<-chan time.Time, delay time.Duration) {
	if *timer == nil {
		*timer = time.NewTimer(delay)
	} else {
		if !(*timer).Stop() {
			select {
			case <-(*timer).C:
			default:
			}
		}
		(*timer).Reset(delay)
	}
	*ch = (*timer).C
}

func stopTimer(timer **time.Timer, ch *<-chan time.Time) {
	if *timer != nil && !(*timer).Stop() {
		select {
		case <-(*timer).C:
		default:
		}
	}
	*ch = nil
}

type lockedExecutor struct {
	mu     sync.Mutex
	client *rcon.Client
}

func (l *lockedExecutor) Execute(command string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.client.Execute(command)
}
