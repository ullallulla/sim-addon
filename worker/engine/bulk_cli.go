package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const bulkCLIDir = "cmd/needsim_bulk"

func bulkCLISourceSHA256() string {
	sum := sha256.Sum256([]byte(bulkCLISource))
	return hex.EncodeToString(sum[:])
}

// bulkCLISource is compiled temporarily inside the pinned WoWSims Forever source
// tree during `needsim engine build`, then removed so tracked upstream files stay
// completely untouched. It exposes the pinned engine's sim/core/bulk package over
// files and NDJSON progress lines.
const bulkCLISource = `//go:build with_db

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/wowsims/forever/sim"
	"github.com/wowsims/forever/sim/core/bulk"
	"github.com/wowsims/forever/sim/core/proto"
	"github.com/wowsims/forever/sim/core/simsignals"
	"google.golang.org/protobuf/encoding/protojson"
	googleProto "google.golang.org/protobuf/proto"
)

var Version string

func init() {
	sim.RegisterAll()
}

type progressLine struct {
	Stage               string  ` + "`json:\"stage\"`" + `
	CompletedSims       int32   ` + "`json:\"completed_sims\"`" + `
	TotalSims           int32   ` + "`json:\"total_sims\"`" + `
	CompletedIterations int32   ` + "`json:\"completed_iterations\"`" + `
	TotalIterations     int32   ` + "`json:\"total_iterations\"`" + `
	DPS                 float64 ` + "`json:\"dps\"`" + `
}

func stageName(stage proto.BulkSimStage) string {
	switch stage {
	case proto.BulkSimStage_BulkSimStageLow:
		return "low"
	case proto.BulkSimStage_BulkSimStageMedium:
		return "medium"
	case proto.BulkSimStage_BulkSimStageHigh:
		return "high"
	case proto.BulkSimStage_BulkSimStageFinalist:
		return "finalist"
	case proto.BulkSimStage_BulkSimStageComplete:
		return "complete"
	case proto.BulkSimStage_BulkSimStageError:
		return "error"
	default:
		return strings.ToLower(strings.TrimPrefix(stage.String(), "BulkSimStage"))
	}
}

func main() {
	log.SetOutput(os.Stderr)
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: needsim-bulk <version|count|run> [flags]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(Version)
	case "count":
		runCount(os.Args[2:])
	case "run":
		runBulk(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		os.Exit(2)
	}
}

func runCount(args []string) {
	flags := flag.NewFlagSet("count", flag.ExitOnError)
	infile := flags.String("infile", "", "path to BulkCombinationCountRequest JSON")
	if err := flags.Parse(args); err != nil {
		os.Exit(2)
	}
	if *infile == "" {
		fmt.Fprintln(os.Stderr, "--infile is required")
		os.Exit(2)
	}
	data, err := os.ReadFile(*infile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read input: %v\n", err)
		os.Exit(1)
	}
	req := &proto.BulkCombinationCountRequest{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(data, req); err != nil {
		fmt.Fprintf(os.Stderr, "decode request: %v\n", err)
		os.Exit(1)
	}
	res := bulk.BulkCombinationCount(req)
	out, err := protojson.MarshalOptions{EmitUnpopulated: true}.Marshal(res)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode result: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(string(out))
}

func runBulk(args []string) {
	flags := flag.NewFlagSet("run", flag.ExitOnError)
	infile := flags.String("infile", "", "path to BulkSimRequest JSON")
	outfile := flags.String("outfile", "", "path to write BulkSimResult JSON")
	abortOnStdinEOF := flags.Bool("abort-on-stdin-eof", false, "abort the bulk simulation when stdin closes")
	excludeEquippedSlots := flags.String("exclude-equipped-slots", "", "comma-separated equipment slot indices to exclude from generated candidates")
	if err := flags.Parse(args); err != nil {
		os.Exit(2)
	}
	if *infile == "" {
		fmt.Fprintln(os.Stderr, "--infile is required")
		os.Exit(2)
	}
	excludedSlots, err := parseSlotIndices(*excludeEquippedSlots)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid --exclude-equipped-slots: %v\n", err)
		os.Exit(2)
	}
	data, err := os.ReadFile(*infile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read input: %v\n", err)
		os.Exit(1)
	}
	req := &proto.BulkSimRequest{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(data, req); err != nil {
		fmt.Fprintf(os.Stderr, "decode request: %v\n", err)
		os.Exit(1)
	}
	if len(excludedSlots) > 0 && len(req.GetCandidates()) == 0 {
		genReq := googleProto.Clone(req).(*proto.BulkSimRequest)
		clearEquipmentSlots(genReq, excludedSlots)
		if err := bulk.EnsureBulkSimCandidatesGenerated(genReq); err != nil {
			fmt.Fprintf(os.Stderr, "generate candidates: %v\n", err)
			os.Exit(1)
		}
		req.Candidates = genReq.Candidates
	} else {
		if err := bulk.EnsureBulkSimCandidatesGenerated(req); err != nil {
			fmt.Fprintf(os.Stderr, "generate candidates: %v\n", err)
			os.Exit(1)
		}
	}
	applyExplicitItemEnchants(req, excludedSlots)
	reqID := req.GetRequestId()
	if reqID == "" {
		reqID = "needsim-bulk"
	}

	done := make(chan struct{})
	defer close(done)

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-sigCh:
			simsignals.AbortById(reqID)
		case <-done:
		}
	}()
	if *abortOnStdinEOF {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			select {
			case <-done:
			default:
				simsignals.AbortById(reqID)
			}
		}()
	}

	progress := make(chan *proto.ProgressMetrics, 64)
	bulk.BulkSimAsync(req, progress, reqID)

	var finalResult *proto.BulkSimResult
	enc := json.NewEncoder(os.Stdout)
	for metric := range progress {
		if metric == nil {
			continue
		}
		if metric.FinalBulkSimResult != nil {
			finalResult = metric.FinalBulkSimResult
			continue
		}
		if metric.BulkStage != proto.BulkSimStage_BulkSimStageUnknown {
			_ = enc.Encode(progressLine{
				Stage:               stageName(metric.BulkStage),
				CompletedSims:       metric.CompletedSims,
				TotalSims:           metric.TotalSims,
				CompletedIterations: metric.CompletedIterations,
				TotalIterations:     metric.TotalIterations,
				DPS:                 metric.Dps,
			})
		}
	}
	if finalResult == nil {
		fmt.Fprintln(os.Stderr, "bulk simulator exited without a final result")
		os.Exit(1)
	}
	out, err := protojson.MarshalOptions{EmitUnpopulated: true}.Marshal(finalResult)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode result: %v\n", err)
		os.Exit(1)
	}
	if *outfile == "" {
		fmt.Println(string(out))
		return
	}
	if err := os.WriteFile(*outfile, out, 0600); err != nil {
		fmt.Fprintf(os.Stderr, "write output: %v\n", err)
		os.Exit(1)
	}
}

func parseSlotIndices(raw string) (map[int]bool, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	out := map[int]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idx, err := strconv.Atoi(part)
		if err != nil || idx < 0 || idx >= 17 {
			return nil, fmt.Errorf("invalid slot index %q", part)
		}
		out[idx] = true
	}
	return out, nil
}

func clearEquipmentSlots(req *proto.BulkSimRequest, excluded map[int]bool) {
	parties := req.GetBaseRequest().GetRaid().GetParties()
	if len(parties) == 0 || len(parties[0].GetPlayers()) == 0 {
		return
	}
	items := parties[0].GetPlayers()[0].GetEquipment().GetItems()
	for idx := range excluded {
		if idx >= 0 && idx < len(items) {
			items[idx] = &proto.ItemSpec{}
		}
	}
}

type itemEnchantKey struct {
	id           int32
	randomSuffix int32
}

// applyExplicitItemEnchants preserves each user-selected item's exact enchant
// (including 0 for unenchanted items, or the real enchant on a bag item) instead
// of upstream bulk generator's default carry-over from the equipped slot.
func applyExplicitItemEnchants(req *proto.BulkSimRequest, excludedSlots map[int]bool) {
	settings := req.GetBulkSettings()
	if settings == nil || len(settings.GetItems()) == 0 || len(settings.GetEnchants()) > 0 {
		return
	}
	player := req.GetBaseRequest().GetRaid().GetParties()[0].GetPlayers()[0]
	baseItems := player.GetEquipment().GetItems()
	isEnchanter := player.GetProfession1() == proto.Profession_Enchanting || player.GetProfession2() == proto.Profession_Enchanting

	selectedEnchants := map[itemEnchantKey][]int32{}
	for _, spec := range settings.GetItems() {
		if spec == nil || spec.GetId() == 0 {
			continue
		}
		key := itemEnchantKey{id: spec.GetId(), randomSuffix: spec.GetRandomSuffix()}
		list := selectedEnchants[key]
		exists := false
		for _, e := range list {
			if e == spec.GetEnchant() {
				exists = true
				break
			}
		}
		if !exists {
			selectedEnchants[key] = append(list, spec.GetEnchant())
		}
	}

	expanded := make([]*proto.BulkGearCandidate, 0, len(req.Candidates))
	for _, cand := range req.Candidates {
		if cand == nil || cand.Gear == nil {
			continue
		}
		variants := []*proto.EquipmentSpec{cand.Gear}
		for slotIdx, item := range cand.Gear.Items {
			if item == nil || item.GetId() == 0 {
				continue
			}
			key := itemEnchantKey{id: item.GetId(), randomSuffix: item.GetRandomSuffix()}
			enchants, hasSelected := selectedEnchants[key]
			isSameAsBase := !excludedSlots[slotIdx] && slotIdx < len(baseItems) && baseItems[slotIdx] != nil &&
				baseItems[slotIdx].GetId() == item.GetId() && baseItems[slotIdx].GetRandomSuffix() == item.GetRandomSuffix()
			if !hasSelected {
				continue
			}
			var choices []int32
			if isSameAsBase {
				choices = append(choices, baseItems[slotIdx].GetEnchant())
				for _, e := range enchants {
					if e != baseItems[slotIdx].GetEnchant() {
						choices = append(choices, e)
					}
				}
			} else {
				choices = enchants
			}
			isRing := proto.ItemSlot(slotIdx) == proto.ItemSlot_ItemSlotFinger1 || proto.ItemSlot(slotIdx) == proto.ItemSlot_ItemSlotFinger2
			if isRing && !isEnchanter {
				choices = []int32{0}
			}
			if len(choices) == 1 {
				for _, v := range variants {
					v.Items[slotIdx].Enchant = choices[0]
				}
				continue
			}
			next := make([]*proto.EquipmentSpec, 0, len(variants)*len(choices))
			for _, v := range variants {
				for _, e := range choices {
					cloned := googleProto.Clone(v).(*proto.EquipmentSpec)
					cloned.Items[slotIdx].Enchant = e
					next = append(next, cloned)
				}
			}
			variants = next
		}
		for _, gear := range variants {
			expanded = append(expanded, &proto.BulkGearCandidate{
				Index: int32(len(expanded)),
				Gear:  gear,
			})
		}
	}
	req.Candidates = expanded
}
`

// buildBulkCLI compiles the companion needsim-bulk binary against the pinned
// upstream source tree and removes the temporary command directory afterwards.
func buildBulkCLI(ctx context.Context, p paths, lock Lock, buildEnvironment []string, log io.Writer) (string, error) {
	dir := filepath.Join(p.source, filepath.FromSlash(bulkCLIDir))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(bulkCLISource), 0644); err != nil {
		return "", err
	}
	temporaryBinary := p.bulkBinary + ".building"
	defer os.Remove(temporaryBinary)
	if err := run(ctx, p.source, buildEnvironment, log, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-p=2", "-tags=with_db",
		"-ldflags=-X main.Version="+lock.Revision+" -s -w", "-o", temporaryBinary, "./"+bulkCLIDir); err != nil {
		return "", fmt.Errorf("build needsim-bulk: %w", err)
	}
	digest, err := fileSHA256(temporaryBinary)
	if err != nil {
		return "", err
	}
	if err := os.Rename(temporaryBinary, p.bulkBinary); err != nil {
		return "", err
	}
	return digest, nil
}
