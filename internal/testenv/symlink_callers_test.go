package testenv

import (
	"bytes"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// windowsTestFiles returns every _test.go file of this module that builds for Windows.
func windowsTestFiles(t *testing.T) (root string, files []string) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %s: %v", root, err)
	}
	windows := build.Default
	windows.GOOS = "windows"
	windows.GOARCH = "amd64"
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == root {
				return nil
			}
			switch entry.Name() {
			case ".git", ".upstream", "node_modules", "testdata", "target":
				return filepath.SkipDir
			case "tmp":
				// Scratch that git ignores (`tmp/` in .gitignore), not the repository's code.
				return filepath.SkipDir
			}
			// A nested module cannot import this package.
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		match, err := windows.MatchFile(filepath.Dir(path), entry.Name())
		if err != nil || !match {
			return err
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return root, files
}

// Every test in this module that builds for Windows creates symbolic links
// through Symlink. It then skips, naming Developer Mode, only when Windows
// refuses the symlink privilege, and runs where the privilege is held. A
// direct os.Symlink call fails the test on such a host instead.
func TestWindowsTestsCreateSymlinksThroughSymlink(t *testing.T) {
	root, files := windowsTestFiles(t)
	call := []byte("os." + "Symlink(")
	var direct []string
	for _, path := range files {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(source, call) {
			rel, _ := filepath.Rel(root, path)
			direct = append(direct, filepath.ToSlash(rel))
		}
	}
	if len(direct) > 0 {
		t.Fatalf("tests that build for Windows call os.Symlink directly; use testenv.Symlink:\n%s", strings.Join(direct, "\n"))
	}
}

// fileSymlinkCallers lists every function that may call Symlink, keyed by "module-relative file::function". Symlink skips on a Windows host without the symlink privilege, so a caller belongs here only when its behavior depends on a file symbolic link or on a link whose target is missing or cyclic, which a privilege-free junction cannot stand in for. A link to an existing directory uses RequireDirectoryLink and runs on stock Windows.
var fileSymlinkCallers = map[string]string{
	"ai/auth_create_through_link_eloop_test.go::TestAuthStorageCreateThroughSymlinkChainFollowsTheKernelsLimit":                                                "dangling and cyclic file links; the directory-loop link uses RequireDirectoryLink",
	"ai/auth_store_fs_error_upstream_test.go::symlinkedReadOnlyStore":                                                                                          "file link; the store path itself is a symlink to a read-only target file",
	"ai/auth_store_fs_error_upstream_test.go::danglingStoreInMissingDir":                                                                                       "dangling file link; the store path is a symlink into a missing directory, which a junction cannot express",
	"chord/nextnode/tui/tui_actions_test.go::TestAttachingAFileShowsThePathByItsTextBeforeTheYesRefusesADirectoryAMissingFileAndOneOver16MiBAlikeOpusL2E5E9":   "file link; after the yes the file the link names is asked about again",
	"chord/nextnode/tui/tui_actions_test.go::TestAttachingAFileReadsOnlyTheFileConfirmedAParentDirectorySwappedForALinkAfterTheYesIsRefusedOpusR1":             "file link; the test attaches a link to a file and the attach must read the confirmed file only",
	"chord/nextnode/plugins/plugins_watcher_test.go::TestTheWatcherAndLinksSurvivesALinkLoopCreatedUnderARootItsStatNeverEscapesTheCallbackAndStillMarksItSol": "cyclic link; a junction names only an existing directory, so the loop (`a/loop` -> `loop`) needs a real symbolic link",
	"chord/nextnode/http/file_test.go::TestFileResponseWithARootRefusesAFileWhoseRealPathLiesOutsideIt403ServesOneInside":                                      "file link; the response's real path is a file outside the root that the link names",
	"coding/extension/host/subprocess/host_file_mutation_test.go::TestFileMutationEnterFailsForAnUnresolvablePath":                                             "cyclic file links; a junction names only an existing directory, so the loop that makes the path unresolvable needs a file link",
	"coding/extension/host/subprocess/sdk_fingerprint_marker_test.go::TestBuilderRecordsTheSDKFingerprintByReplacingTheMarker":                                 "dangling file link where the marker goes; a junction cannot point at a missing target",
	"internal/codingagent/canonical_path_windows_test.go::TestCanonicalizePathResolvesRootedLinkTargetsBeyondVolumeMounts":                                     "rooted link; a junction stores only an absolute target, so the rooted relative target `\\dir` needs a real symbolic link",
	"internal/codingagent/canonical_path_windows_test.go::TestCanonicalizePathResolvesRootedLinkOnLinkDriveNotProcessDrive":                                    "rooted link; a junction stores only an absolute target, so the rooted relative target `\\dir` needs a real symbolic link",
	"coding/pigletbuild/node_cell_test.go::TestBuildNodeCellEmbedsMemberSources":                                                                               "file link; npm's node_modules/.bin entries link to package files, and the cell keeps them as links (the test skips the links on Windows)",
	"internal/codingagent/tools/with_file_mutation_queue_test.go::TestWithFileMutationQueueSharesOneSlotForSymlinkAliases":                                     "file link; the test shares one queue slot between a file and its alias",
	"internal/codingagent/tools/mutation_queue_alias_test.go::mutationAlias":                                                                                   "file link; the control case of D190 links one file to its target, which Pi's realpath key already shares",
	"test/extension-conformance/file_mutation_queue_test.go::TestConformance_FileMutationQueueAgreesAcrossSDKs":                                                "file link; the test shares one mutation slot between a file, its alias and a link loop",
	"bench/k8s/cmd/k8sbench/bundle_test.go::TestPiAgentPackagesTree":                                                                                           "file link; the tree hash must reject a link to a file",
	"env/remote_direct_test.go::TestRemoteExecutionEnvDirectOperations":                                                                                        "file link; the test resolves the link to the renamed file",
	"internal/installchange/installchange_test.go::TestTrackerFollowsASymlinkedExecutable":                                                                     "file link; the tracked install is an executable file reached through a link",
	"coding/cli/self_update_contract_test.go::TestStandaloneUpdateLocksThroughReceiptRollback":                                                                 "file link; the Windows branch returns first",
	"coding/cli/self_update_npm_registry_test.go::isolatedNpmBin":                                                                                              "file link",
	"coding/cli/self_update_npm_registry_test.go::TestIsolatedNpmBinBypassesVersionManagerWrapper":                                                             "file link",
	"bench/k8s/cmd/k8sbench/bundle_test.go::fakeBundle":                                                                                                        "file link; npm's node_modules/.bin entries link to package files, and the bundle pack must keep them as links",
	"coding/extension/host/runtimecell/cache_identity_test.go::TestPublishedEntryRejectsForeignIdentity":                                                       "file link",
	"coding/mcpext/connection_test.go::TestMCPConnectionsExpandsTildeInTheCommandArgumentsAndCwdOfStdioServers":                                                "file link; the test skips on Windows",
	"coding/packagecontent/entry_shapes_test.go::TestExtensionDirectoryFollowsSymlinksAndIgnoreFiles":                                                          "file link",
	"coding/packagecontent/packagecontent_test.go::TestValidateRejectsSymlinkedManifest":                                                                       "file link",
	"durable/env/node/watch_link_alias_test.go::TestNodeFileWatcherReportsALinkedTargetForAnEventNamedByTheResolvedFile":                                       "file link; the watcher follows a link to a file",
	"durable/env/node/filesystem_test.go::TestFilesystemListsSymlinksAsSymlinks":                                                                               "file link",
	"coding/extension/host/runtimecell/hash_go_module_single_read_test.go::writeSyntheticModule":                                                               "file link; the golden digest covers a link to a file (the caller skips on Windows)",
	"internal/atomicfile/atomicfile_windows_test.go::TestWindowsWriteFileFollowsASymbolicLink":                                                                 "file link; the write follows a link to a file and the link stays a link",
	"durable/env/node/filesystem_test.go::TestFilesystemReturnsFileInfoForFilesDirectoriesAndSymlinksWithoutFollowingSymlinks":                                 "file link; the directory case uses RequireDirectoryLink",
	"durable/tools/tools_test.go::TestEditEditsRegularFilesThroughSymlinks":                                                                                    "file link",
	"durable/tools/tools_test.go::TestEditSerializesConcurrentEditsThroughCanonicalAndSymlinkPaths":                                                            "file link",
	"coding/pigletbuild/node_cell_test.go::TestBuildNodeCellRefusesALinkWithAParentStepAfterAName":                                                             "file link; the link names a file through a `lib/..` step, which a junction (an existing directory only) cannot express",
	"coding/pigletbuild/node_cell_test.go::TestBuildNodeCellNamesTheExtensionDirectoryForALinkThatLeavesIt":                                                    "file links to a file with absolute and parent-climbing targets; a junction stores only an absolute directory target",
	"coding/pigletbuild/node_binary_test.go::nodeLinkFixtures":                                                                                                 "file link; npm's node_modules/.bin entries link to package files, and the extraction must recreate them as links",
	"coding/pigletbuild/records_test.go::TestHashTreeExcludesVirtualenvArtifacts":                                                                              "file link",
	"coding/pigletbuild/records_test.go::TestHashTreeIgnoresMarkdownSymlinksAndRejectsSourceSymlinks":                                                          "file link",
	"coding/piglet/release/store_security_test.go::TestInventoryRejectsManagedSymlinkAncestors":                                                                "file link; the directory case uses RequireDirectoryLink",
	"automation/ci/fixtureguard/main_test.go::TestTermsFileSymlinkAndBOM":                                                                                      "file link; the test passes a terms file that is a link to a file inside the repository, which the guard must reject",
	"internal/codingagent/resources_test.go::TestDedupFallbackOnBrokenSymlink":                                                                                 "link to a missing target",
	"internal/codingagent/resources_test.go::TestDedupSymlinkLoopGuarded":                                                                                      "cyclic links",
	"internal/codingagent/resources_test.go::TestResourceSymlinkDedup":                                                                                         "file link",
	"internal/codingagent/selfupdate_tier_test.go::TestAC2ResolveSelfUpdateTier":                                                                               "file link",
	"internal/codingagent/selfupdate_tier_test.go::TestResolveSelfUpdateTier_SymlinkedBinaryResolvesToTarget":                                                  "file link",
	"internal/codingagent/session_continue_test.go::TestListSessionsAcrossRootIgnoresSymlinkToFile":                                                            "file link",
	"internal/codingagent/skill_collision_test.go::TestDeduplicateSkillsCollisionDiagnostics":                                                                  "file link",
	"internal/codingagent/tools/find_upstream_test.go::TestSearchToolsResolveAgentBinAtCallTime":                                                               "file link",
	"internal/codingagent/tools/mutation_queue_fifo_test.go::TestFileMutationQueue_PropagatesNonMissingPathError":                                              "cyclic links",
	"internal/codingagent/tools/mutation_queue_upstream_test.go::testMutationOrder":                                                                            "file link",
	"internal/codingagent/tools/zz_review_fifo_test.go::TestReviewWriteQueueErrorVisible":                                                                      "cyclic links",
	"internal/pilock/legacy_test.go::TestLegacyReplacementRefusesChangedIdentity":                                                                              "file link",
	"internal/pilock/legacy_test.go::TestLegacyUpgradePreservesOtherPaths":                                                                                     "file link; the directory case uses RequireDirectoryLink",
	"ai/auth_dangling_link_test.go::TestAuthStorageCreatesTheTargetOfADanglingSymlinkedAuthFile":                                                               "dangling file link; auth.json links to a shared file that does not exist yet, and a junction cannot point at a missing target",
	"ai/auth_dangling_link_test.go::TestFileModelsStoreCreatesTheTargetOfADanglingSymlinkedFile":                                                               "dangling file link; the store file links to a target that does not exist yet, and a junction cannot point at a missing target",
	"internal/pilock/symlink_alias_test.go::TestAuthLocksShareOneLockAcrossSymlinkedPaths":                                                                     "file link; the alias names the real auth.json file, which a junction (an existing directory only) cannot express",
	"internal/pilock/symlink_alias_test.go::TestAuthLockOfASymlinkedFileInAnotherDirectoryIsTheRealFilesLock":                                                  "file link; the agent directory's auth.json links to a shared file",
	"internal/pilock/symlink_alias_test.go::TestSettingsLockStaysOnTheGivenPath":                                                                               "file link; the alias names the settings file",
	"internal/pilock/link_test.go::linkLockPath":                                                                                                               "file link; the directory cases use RequireDirectoryLink",
	"bench/k8s/cmd/k8sbench/arms_test.go::fakeArmInstall":                                                                                                      "file link; npm's node_modules/.bin entry links to the package's bin file",
	"bench/k8s/cmd/k8sbench/arms_test.go::TestCheckArm":                                                                                                        "file link; the arm check rejects a .bin entry that links to a file outside the arm",
	"coding/discover_extensions_test.go::TestDiscoverExtensionPathsReadsManifestsLinksAndConfiguredPathsAsPi":                                                  "link to a missing target; discovery takes a dangling *.ts link by its directory entry type",
	"coding/pigletbuild/source_identity_stream_test.go::TestPigSourceIdentityHashesASymlinkByItsTarget":                                                        "file link; the identity hashes a link by its target text",
	"internal/nodefs/readdir_test.go::TestEntryKindClassifiesLikePisCollectors":                                                                                "link to a missing target; the directory link uses RequireDirectoryLink",
	"env/daemon/list_test.go::TestListFilesListsSymbolicLinksWithoutFollowingThem":                                                                             "a link to a missing target and directory links, one of them a loop; the listing reports each as a link without following it",
	"internal/codingagent/context_files_symlink_test.go::TestLoadProjectContextFilesNestedWorktreeSymlinkedContext":                                            "file link; AGENTS.md in a nested worktree links to the main repo's file (#10681)",
	"automation/ci/preflight/scanner_test.go::TestSymlinksOfAPRAreNotFollowed":                                                                                 "file link; the pull request's head commits a link to a file outside the checkout, which the scan must flatten instead of following",
	"automation/ci/preflight/scanner_test.go::TestFlattenSymlinksNeverEntersALink":                                                                             "file links, one relative; the directory link uses RequireDirectoryLink",
	"coding/extension/host/runtimecell/sdk_tree_memo_test.go::TestSDKTreeHashIsTheHashOfTheFilesWhereverItIsAnsweredFrom":                                      "file link; the staged SDK tree hash must see a file link appear or replace a file (the memo hashes files, not directory links)",
	"coding/extension/host/runtimecell/sdk_tree_memo_test.go::TestStagedSDKHashFollowsEveryChangeOfASizeATimeOrTheFiles":                                       "file link; the staged SDK tree hash must see a file link appear or replace a file (the memo hashes files, not directory links)",
	"coding/extension/host/runtimecell/sdk_tree_memo_test.go::TestStagedSDKHashDoesNotAnswerToWhatTheHashIgnores":                                              "file link; the staged SDK tree hash must see a file link appear or replace a file (the memo hashes files, not directory links)",
	"coding/mcpext/storage_create_race_internal_test.go::TestFileAuthStorageBackendCreatesOwnerOnlyAndFollowsDanglingSymlink":                                  "dangling file link; the create must follow the link and create its target file, which a junction cannot express",
}

// Windows-building tests keep Symlink for file links only, so the directory-link behavior they exercise runs on a stock Windows host.
func TestSymlinkCallersAreFileOrUnresolvableLinks(t *testing.T) {
	root, files := windowsTestFiles(t)
	found := map[string]bool{}
	for _, path := range files {
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		// The package's own tests call Symlink unqualified; other files may rename or dot-import it.
		local := ""
		if parsed.Name.Name == "testenv" {
			local = "."
		}
		for _, spec := range parsed.Imports {
			if spec.Path.Value != `"github.com/MichaelKinsy/PiG/internal/testenv"` {
				continue
			}
			local = "testenv"
			if spec.Name != nil {
				local = spec.Name.Name
			}
		}
		if local == "" || local == "_" {
			continue
		}
		callsSymlink := func(call *ast.CallExpr) bool {
			switch fun := call.Fun.(type) {
			case *ast.Ident:
				return local == "." && fun.Name == "Symlink"
			case *ast.SelectorExpr:
				pkg, ok := fun.X.(*ast.Ident)
				return ok && local != "." && pkg.Name == local && fun.Sel.Name == "Symlink"
			}
			return false
		}
		for _, declaration := range parsed.Decls {
			// A call in a package-level function literal belongs to no function name, so it is keyed by the file alone.
			caller := "<package scope>"
			if function, ok := declaration.(*ast.FuncDecl); ok {
				caller = function.Name.Name
			}
			ast.Inspect(declaration, func(node ast.Node) bool {
				if call, ok := node.(*ast.CallExpr); ok && callsSymlink(call) {
					found[rel+"::"+caller] = true
				}
				return true
			})
		}
	}
	for caller := range found {
		if _, ok := fileSymlinkCallers[caller]; !ok {
			t.Errorf("%s calls testenv.Symlink; use testenv.RequireDirectoryLink for a directory link, or list the caller in fileSymlinkCallers with the reason a file link is required", caller)
		}
	}
	for caller := range fileSymlinkCallers {
		if !found[caller] {
			t.Errorf("fileSymlinkCallers lists %s, which no longer calls testenv.Symlink", caller)
		}
	}
}
