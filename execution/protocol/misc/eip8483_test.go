// Copyright 2026 The Erigon Authors
// This file is part of Erigon.
//
// Erigon is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// Erigon is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with Erigon. If not, see <http://www.gnu.org/licenses/>.

package misc_test

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/erigontech/erigon/common"
	"github.com/erigontech/erigon/common/log/v3"
	"github.com/erigontech/erigon/db/datadir"
	"github.com/erigontech/erigon/db/kv/temporal/temporaltest"
	"github.com/erigontech/erigon/db/state/execctx/execctxapi"
	"github.com/erigontech/erigon/execution/chain"
	"github.com/erigontech/erigon/execution/protocol"
	"github.com/erigontech/erigon/execution/protocol/misc"
	"github.com/erigontech/erigon/execution/protocol/params"
	"github.com/erigontech/erigon/execution/protocol/rules/ethash"
	"github.com/erigontech/erigon/execution/protocol/rules/merge"
	"github.com/erigontech/erigon/execution/state"
	"github.com/erigontech/erigon/execution/tracing"
	"github.com/erigontech/erigon/execution/types"
	"github.com/erigontech/erigon/execution/types/accounts"
	"github.com/erigontech/erigon/execution/vm"
)

func TestPQRegistrationDefaultAddresses(t *testing.T) {
	t.Parallel()
	require.Equal(
		t,
		common.HexToAddress("0x0000cb477fCdAFcE22307a89f990BFF8f87795Aa"),
		params.PQValidatorRegistrationAddress.Value(),
	)
	require.Equal(
		t,
		common.HexToAddress("0x000018973c6adDcd2AbdDE521F97BC7Bc5F4B9a3"),
		params.PQBuilderRegistrationAddress.Value(),
	)
	require.Equal(t, byte(0x05), types.PQValidatorRegistrationRequestType)
	require.Equal(t, byte(0x06), types.PQBuilderRegistrationRequestType)
}

func TestSystemContractsIncludePQRegistrationInBogota(t *testing.T) {
	t.Parallel()
	cfg := chain.AllProtocolChanges.Copy()
	cfg.BogotaTime = common.NewUint64(100)

	preContracts := cfg.SystemContracts(99)
	require.NotContains(t, preContracts, "PQ_VALIDATOR_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS")
	require.NotContains(t, preContracts, "PQ_BUILDER_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS")

	bogotaContracts := cfg.SystemContracts(100)
	require.Equal(t, params.PQValidatorRegistrationAddress, bogotaContracts["PQ_VALIDATOR_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS"])
	require.Equal(t, params.PQBuilderRegistrationAddress, bogotaContracts["PQ_BUILDER_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS"])
}

func TestDequeuePQRegistrationRequests_EmptyCodeReturnsError(t *testing.T) {
	t.Parallel()
	db := temporaltest.NewTestDB(t, datadir.New(t.TempDir()))
	tx, domains := temporaltest.NewTestTxSD(t, db)
	statedb := state.New(state.NewReaderV3(domains.AsStateGetter(tx, execctxapi.StateGetterOptions{})))
	defer statedb.Close()

	require.NoError(t, statedb.CreateAccount(params.PQValidatorRegistrationAddress, true))
	_, err := misc.DequeuePQValidatorRegistrationRequests(noopSyscall, statedb, params.PQValidatorRegistrationAddress)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Empty Code")

	require.NoError(t, statedb.CreateAccount(params.PQBuilderRegistrationAddress, true))
	_, err = misc.DequeuePQBuilderRegistrationRequests(noopSyscall, statedb, params.PQBuilderRegistrationAddress)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Empty Code")
}

func TestMergeFinalizeCollectsEIP8483PQRegistrations(t *testing.T) {
	t.Parallel()
	db := temporaltest.NewTestDB(t, datadir.New(t.TempDir()))
	tx, domains := temporaltest.NewTestTxSD(t, db)
	statedb := state.New(state.NewReaderV3(domains.AsStateGetter(tx, execctxapi.StateGetterOptions{})))
	defer statedb.Close()

	cfg := chain.AllProtocolChanges.Copy()
	cfg.BogotaTime = common.NewUint64(0)

	// Deploy minimal STOP bytecode for earlier Electra/Amsterdam system contracts
	for _, addr := range []accounts.Address{
		cfg.GetWithdrawalRequestContract(),
		cfg.GetConsolidationRequestContract(),
		cfg.GetBuilderDepositContract(),
		cfg.GetBuilderExitContract(),
	} {
		require.NoError(t, statedb.CreateAccount(addr, true))
		require.NoError(t, statedb.SetCode(addr, []byte{byte(vm.STOP)}, tracing.CodeChangeContractCreation))
	}

	// Deploy real sys-asm#60 EIP-8483 validator contract with 1 queued registration
	valAddr := cfg.GetPQValidatorRegistrationRequestContract()
	require.NoError(t, statedb.CreateAccount(valAddr, true))
	require.NoError(t, statedb.SetCode(valAddr, misc.PQValidatorRegistrationRequestCode, tracing.CodeChangeContractCreation))
	for slot, hexVal := range map[uint64]string{
		3: "0x0000000000000000000000000000000000000000000000000000000000000001",
		4: "0x0000000000000000000000008483000000000000000000000000000000000a11",
		5: "0x0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20",
		6: "0x2122232425262728292a2b2c2d2e2f303132333435363738393a3b3c3d3e3f40",
		7: "0x4142434445464748494a4b4c4d4e4f505152535455565758595a5b5c5d5e5f60",
		8: "0x6162636465666768696a6b6c6d6e6f7000000000000000000000000000000000",
	} {
		k := accounts.InternKey(common.BigToHash(uint256.NewInt(slot).ToBig()))
		v := new(uint256.Int).SetBytes(common.FromHex(hexVal))
		require.NoError(t, statedb.SetState(valAddr, k, *v))
	}

	// Deploy real sys-asm#60 EIP-8483 builder contract with 1 queued registration
	bldAddr := cfg.GetPQBuilderRegistrationRequestContract()
	require.NoError(t, statedb.CreateAccount(bldAddr, true))
	require.NoError(t, statedb.SetCode(bldAddr, misc.PQBuilderRegistrationRequestCode, tracing.CodeChangeContractCreation))
	for slot, hexVal := range map[uint64]string{
		3: "0x0000000000000000000000000000000000000000000000000000000000000001",
		4: "0x0000000000000000000000008483000000000000000000000000000000000b11",
		5: "0x8182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9fa0",
		6: "0xa1a2a3a4a5a6a7a8a9aaabacadaeafb0b1b2b3b4b5b6b7b8b9babbbcbdbebfc0",
		7: "0xc1c2c3c4c5c6c7c8c9cacbcccdcecfd00000000000000000000000000000000",
	} {
		k := accounts.InternKey(common.BigToHash(uint256.NewInt(slot).ToBig()))
		v := new(uint256.Int).SetBytes(common.FromHex(hexVal))
		require.NoError(t, statedb.SetState(bldAddr, k, *v))
	}

	header := &types.Header{
		Number:     *uint256.NewInt(1),
		Time:       12,
		Difficulty: *merge.ProofOfStakeDifficulty,
		GasLimit:   30_000_000,
	}
	engine := merge.New(ethash.NewFaker())
	syscall := func(contract accounts.Address, data []byte) ([]byte, error) {
		return protocol.SysCallContract(contract, data, cfg, statedb, header, engine, false, vm.Config{}, nil)
	}

	requests, err := engine.Finalize(cfg, header, statedb, nil, nil, nil, nil, syscall, false, log.New())
	require.NoError(t, err)
	require.Len(t, requests, 2)

	require.Equal(t, types.PQValidatorRegistrationRequestType, requests[0].Type)
	require.Len(t, requests[0].RequestData, types.PQValidatorRegistrationRequestDataLen)
	valSrc := common.HexToAddress("0x8483000000000000000000000000000000000a11")
	require.Equal(t, valSrc[:], requests[0].RequestData[:20])

	require.Equal(t, types.PQBuilderRegistrationRequestType, requests[1].Type)
	require.Len(t, requests[1].RequestData, types.PQBuilderRegistrationRequestDataLen)
	bldSrc := common.HexToAddress("0x8483000000000000000000000000000000000b11")
	require.Equal(t, bldSrc[:], requests[1].RequestData[:20])
}
