"""Generate planning's public Go structs from the engine schema and reviewed units."""
import argparse
import json
import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--units", type=Path, default=ROOT / "internal/planwire/units.tsv")
args = parser.parse_args()
units = dict(line.split() for line in args.units.read_text().splitlines()
             if line.strip() and not line.lstrip().startswith("#"))
schema = json.loads((ROOT / "internal/validation/schemas.json").read_text())
nodes = schema["nodes"]
types = {}
decls = {}
# Prefer stable named schemas for components shared by different plan sections.
names = schema["names"]
object_names = {
    names[source + "Schema"]: dest for source, dest in {
        "NetWorthInput": "Plan", "Earner": "Earner", "ScaleBackConfig": "ContributionScaleBack",
        "ContributionPhase": "ContributionPhase", "LifeEvent": "LifeEvent",
        "GoalAllocation": "GoalAllocation", "MilestoneEvent": "MilestoneEvent",
        "FamilyGoalKid": "FamilyGoalChild", "RelocationLocation": "RelocationLocation",
    }.items()
}
# These anonymous schema objects have useful domain names.
path_names = {
    "householdBenefits.accounts[].designatedRoth.beneficiary.receipt": "InheritedWorkplaceRothReceipt",
    "householdBenefits.accounts[].designatedRoth.beneficiary.administratorSchedule": "WorkplaceRothAdministratorSchedule",
    "householdBenefits.accounts[].events[].rothCashPayout": "WorkplaceRothCashPayout",
    "householdBenefits.accounts[].events[].rothCashPayout.penaltyException": "WorkplaceRothException",
    "householdBenefits.accounts[].designatedRoth.inPlanRollovers[]": "WorkplaceRothRolloverBasis",
    "householdBenefits.accounts[].designatedRoth.publicSafetyServiceAtSeparation": "WorkplacePublicSafetyService",
    "householdBenefits.accounts[].designatedRoth.beneficiary": "WorkplaceRothBeneficiary",
    "householdBenefits.accounts[].designatedRoth.beneficiary.planAllocatedMinimums[]": "WorkplaceRothAllocatedMinimum",
    "budgetExpenseLinks.entries[]": "BudgetExpenseElection",
    "budgetExpenseSchedule.bills[]": "BudgetExpenseSource",
    "budgetExpenseSchedule.bills[].occurrences[]": "BudgetExpenseOccurrence",
    "householdRmd.qualifiedCharitableDistributions[]": "QualifiedCharitableDistribution",
    "householdRmd.marketplaceCoverage": "MarketplaceCoverage",
    "householdRmd.retirementEarningsTest": "RetirementEarningsTestElection",
    "householdRmd.retirementEarningsTest.reductionFactorAdjustment": "ReductionFactorAdjustmentElection",
    "householdRmd.retirementEarningsTest.monthlyWork[]": "RetirementWorkMonth",
    "householdRmd.medicareSurcharges": "MedicareSurchargePolicy",
    "householdRmd.medicareSurcharges.people[]": "MedicareBeneficiary",
    "householdRmd.medicareSurcharges.people[].partB": "MedicareCoverageMonths",
    "householdRmd.medicareSurcharges.people[].partD": "MedicareCoverageMonths",
    "householdRmd.medicareSurcharges.historicalIncome[]": "MedicareHistoricalIncome",
    "realEstate[].mortgage.privateMortgageInsurance": "MortgageInsurancePolicy",
    "householdRmd.medicareSurcharges.additionalIncome[]": "MedicareAdditionalIncome",
    "householdBenefits.spousalHsaAllocation": "SpousalHSAAllocation",
    "householdBenefits.spousalHsaAllocation.spouses[]": "HSASpouse",
    "householdBenefits.spousalHsaAllocation.spouses[].coverage[]": "HSACoveragePeriod",
    "householdBenefits.stateTax": "WorkplaceStateTaxElection",
    "householdBenefits.stateTax.move": "WorkplaceResidencyMove",
    "householdBenefits.accounts[]": "BenefitAccount",
    "householdBenefits.accounts[].kind": "BenefitAccountKind",
    "householdBenefits.accounts[].employment": "WorkplaceEmployment",
    "householdBenefits.accounts[].hsaCoverage": "BenefitHSACoverage",
    "householdBenefits.accounts[].events[]": "BenefitAccountEvent",
    "householdRmd.annualTaxAssumptions[]": "DistributionTaxYear",
    "householdRmd.seniorDeductions": "SeniorDeductions",
    "householdRmd.annualTaxAssumptions[].seniorDeductions": "SeniorDeductions",
    "householdRmd.incomeTaxFunding": "IncomeTaxFunding",
    "householdRmd.annualTaxAssumptions[].incomeTaxFunding": "IncomeTaxFunding",
    "householdRmd.incomeTaxFunding.socialSecurityTax": "SocialSecurityTaxElection",
    "householdRmd.annualTaxAssumptions[].incomeTaxFunding.socialSecurityTax": "SocialSecurityTaxElection",
    "householdRmd.accounts[]": "HouseholdIRA",
    "householdRmd.accounts[].beneficiary": "RMDBeneficiary",
    "rmd.beneficiary": "RMDBeneficiary",
    "householdRmd.rothAccounts[]": "HouseholdRothIRA",
    "householdRmd.conversions[]": "HouseholdRothConversion",
    "householdRmd.accounts[].contributions[]": "RetirementContributionSchedule",
    "householdRmd.rothContributionBasis[].exceptions[]": "RothDistributionException",
    "householdRmd.rothContributionBasis[].conversionLayers[]": "OpeningRothConversion",
    "householdRmd.rothContributionBasis[]": "RothContributionBasisElection",
    "householdRmd.withdrawalOrder[]": "RetirementWithdrawalSource",
    "householdRmd.withdrawals": "RetirementWithdrawalSchedule",
    "earners[].healthCoverageBridge": "HealthCoverageBridge",
    "lifeEvents[].parameters.ssSurvivorElection": "SurvivorElection",
    "lifeEvents[].parameters": "LifeEventParameters", "realEstate[]": "RealEstate",
    "realEstate[].mortgage": "Mortgage", "realEstate[].mortgage.refinance": "MortgageRefinance",
    "stocks.individualHoldings[]": "Holding", "accountBalances.traditionalOwners[]": "TraditionalOwner",
    "debts[]": "Debt", "cashFlowIncomes[]": "CashFlowIncome",
    "speculativeInvestments[]": "SpeculativeInvestment", "lumpSumIncomes[]": "LumpSumIncome",
    "socialSecurity[]": "SocialSecurity", "socialSecurity[].earningsHistory[]": "EarningsRecord",
    "divorceQdro.spouseA": "DivorceSpouse", "divorceQdro.spouseB": "DivorceSpouse",
    "taxLossHarvesting.lots[]": "HarvestLot", "taxLots.lots[]": "TaxLot",
    "taxLots.recentPurchases[]": "RecentPurchase",
}
enum_names = {names["FilingStatusSchema"]: "FilingStatus"}
enum_field_names = {"designation": "RMDBeneficiaryDesignation", "openingState": "WorkplaceResidenceState", "postDivorceFilingStatus": "PostDivorceFilingStatus", "incomeBasis": "IncomeBasis"}
# These evidence fields are written by the household, outside the engine schema.
extra_fields = {
    "stocks": [("statement", "*BrokerageStatement"), ("budgetTransferAsOf", "*string")],
    "stocks.individualHoldings[]": [("price", "*UnitPrice")],
    "cash": [("manualObservation", "*ManualCashObservation"),
             ("budgetObservation", "*PlanBudgetObservation")],
}
goal_names = {names[t + "Schema"]: t for t in ("VacationPropertyGoal", "BoatGoal", "VehicleGoal", "RenovationGoal")}
object_names.update(goal_names)


def ident(s):
    parts = re.findall(r"[A-Z]+(?=[A-Z][a-z]|[0-9]|$)|[A-Z]?[a-z]+|[0-9]+|[A-Z]+", s)
    initialisms = {"id", "usd", "ss", "ssdi", "hsa", "ira", "magi", "agi", "ltcg", "apr",
                   "cola", "lt", "fte", "fsa", "ltd", "fra", "aime", "ubia",
                   "qbi", "str", "adr", "rmd", "amt", "nua", "iso", "hoa", "niit",
                   "qlac", "ssn", "espp", "aca", "qdro", "fica", "db", "apy", "ee"}
    return "".join(x.upper() if x.lower() in initialisms else x[:1].upper()+x[1:] for x in parts)


def pathname(path):
    return "".join(ident(part.replace("[]", "")) for part in path.split("."))


def base(index):
    while nodes[index]["kind"] in ("optional", "default"):
        index = nodes[index]["inner"]
    return index


def num_type(path, node):
    unit = units[path]
    if unit == "usd":
        return "USD"
    if unit == "price":
        return "UnitPrice"
    if unit == "number":
        return "Integer" if any(check["kind"] == "number_format" for check in node.get("checks", [])) else "float64"
    raise ValueError(f"Invalid unit at {path}: {unit}")


def data_type(index, path):
    index = base(index)
    n = nodes[index]
    kind = n["kind"]
    if kind == "number":
        return num_type(path, n)
    if kind == "string":
        return "string"
    if kind == "boolean":
        return "bool"
    if kind == "enum":
        if index not in types:
            fallback = enum_field_names.get(path.rsplit(".", 1)[-1], pathname(path) + "Kind")
            field_types = {"householdRmd.rothContributionBasis[].exceptions[].code": "RothExceptionCode",
                           "householdBenefits.spousalHsaAllocation.spouses[].coverage[].coverage": "HSAEligibility",
                           "householdBenefits.accounts[].designatedRoth.beneficiary.administratorSchedule.rule": "WorkplaceRothScheduleRule",
                           "householdBenefits.accounts[].designatedRoth.beneficiary.administratorSchedule.taxRecipient": "WorkplaceRothTaxRecipient",
                           "householdBenefits.accounts[].events[].rothCashPayout.planAccess": "WorkplaceRothAccess",
                           "householdBenefits.accounts[].events[].rothCashPayout.rolloverSource": "WorkplaceRothPayoutSource",
                           "householdBenefits.accounts[].events[].rothCashPayout.penaltyException.code": "WorkplaceRothExceptionCode",
                           "householdBenefits.accounts[].designatedRoth.publicSafetyServiceAtSeparation.category": "WorkplacePublicSafetyClass",
                           "householdBenefits.accounts[].designatedRoth.beneficiary.recipientClass": "WorkplaceRothRecipientClass",
                           "householdBenefits.accounts[].designatedRoth.beneficiary.election": "WorkplaceRothBeneficiaryElection",
                           "householdBenefits.accounts[].designatedRoth.beneficiary.planAtDeath": "WorkplaceRothPlanAtDeath"}
            name = enum_names.get(index, field_types.get(path, fallback))
            types[index] = name
            entries = [f'{name}{ident(v)} {name} = {json.dumps(v)}' for v in n["values"]]
            decls[name] = f"type {name} string\n\nconst (\n" + "\n".join(entries) + "\n)"
        return types[index]
    if kind == "array":
        return "[]" + data_type(n["inner"], path + "[]")
    if kind == "tuple":
        elem, = {data_type(j, path+"[]") for j in n["children"]}
        return f"[{len(n['children'])}]{elem}"
    if kind == "union":
        if "discriminator" in n:
            assert n["discriminator"] == "type" and set(n["children"]) == set(goal_names)
            for j in n["children"]:
                data_type(j, path)
            return "LifestyleGoal"
        assert all(nodes[j]["kind"] == "literal" and isinstance(nodes[j]["values"][0], (int,float)) for j in n["children"])
        return "CapitalGainTargetRate"
    if kind != "object":
        raise ValueError(f"Unhandled {kind} at {path}")
    name = object_names.get(index, path_names.get(path, pathname(path)))
    fields = []
    for key, j in n["fields"]:
        if index in goal_names and key == "type":
            continue  # LifestyleGoal injects the selected discriminator.
        p = f"{path}.{key}" if path else key
        got = data_type(j, p)
        optional = base(j) != j
        option = ""
        if optional and got.startswith("[]"):
            option = ",omitzero"  # Distinguish an empty list from no list.
        elif optional:
            got, option = "*" + got, ",omitempty"
        fields.append(f'{ident(key)} {got} `json:"{key}{option}"`')
    for key, t in extra_fields.get(path, []):
        fields.append(f'{ident(key)} {t} `json:"{key},omitempty"`')
    decl = f"type {name} struct {{\n" + "\n".join(fields) + "\n}"
    if index in types:
        # The same schema is used under different paths. All numeric units must agree.
        assert decl == decls[types[index]], f"Conflicting shape at {path}"
    types[index] = name
    decls[name] = decl
    return name


data_type(schema["names"]["NetWorthInputSchema"], "")
header = """// Code generated by scripts/generate-plan-model.py; DO NOT EDIT.

package planning

// Plan is the full canonical Invest plan. Optional scalars and objects use
// pointers so an explicit zero is distinct from an omitted, defaulted value.
// A nil optional slice omits the field; a non-nil empty slice writes [].
"""
source = header + "\n\n".join(decls[k] for k in ["Plan", *sorted(set(decls)-{"Plan"})]) + "\n"
output = subprocess.run(["gofmt"], input=source.encode(), capture_output=True, check=True)
(ROOT / "planning/model_gen.go").write_bytes(output.stdout)
